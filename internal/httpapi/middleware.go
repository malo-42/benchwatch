package httpapi

import (
	"cmp"
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"strings"
	"time"
)

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyInfo
	keyUser
)

// validRequestID is what an incoming X-Request-ID must look like to be
// kept: anything else is replaced, so that logs stay clean.
var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// requestID returns the ID of the request, or "" outside a request.
func requestID(ctx context.Context) string {
	id, _ := ctx.Value(keyRequestID).(string)
	return id
}

// withRequestID gives each request an ID: the X-Request-ID header of the
// client or of a proxy if it is valid, a random one otherwise. The ID is
// sent back in X-Request-ID, logged, and included in error responses.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Request-ID")
		if !validRequestID.MatchString(id) {
			id = rand.Text()
		}
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyRequestID, id)))
	})
}

// info is filled while a request runs, for its log line and its metrics.
type info struct {
	userID int64
	route  string // the route label when no pattern matched: routeWeb
	stream bool   // an event stream, left out of the durations
}

// requestInfo returns the info of the request of ctx, or a throwaway one
// outside logRequests.
func requestInfo(ctx context.Context) *info {
	if in, ok := ctx.Value(keyInfo).(*info); ok {
		return in
	}
	return &info{}
}

// statusWriter records the status and the size of a response. Unwrap lets
// http.ResponseController reach the underlying writer (to flush, or to
// change a deadline).
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (sw *statusWriter) WriteHeader(status int) {
	if sw.status == 0 {
		sw.status = status
	}
	sw.ResponseWriter.WriteHeader(status)
}

func (sw *statusWriter) Write(p []byte) (int, error) {
	if sw.status == 0 {
		sw.status = http.StatusOK
	}
	n, err := sw.ResponseWriter.Write(p)
	sw.bytes += int64(n)
	return n, err
}

func (sw *statusWriter) Unwrap() http.ResponseWriter {
	return sw.ResponseWriter
}

// logRequests writes one log line per request, once it is answered: the
// route, the status, the size, the duration, the request ID and the user.
// Health checks are logged at debug level only. With m, it also counts the
// request and its duration.
func logRequests(log *slog.Logger, m *metrics, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		in := &info{}
		sw := &statusWriter{ResponseWriter: w}
		r = r.WithContext(context.WithValue(r.Context(), keyInfo, in))
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		elapsed := time.Since(start)
		route := r.Pattern
		if route == "" {
			route = cmp.Or(in.route, routeNone)
		}
		m.observe(route, sw.status, elapsed, in.stream)
		level := slog.LevelInfo
		switch {
		case sw.status >= 500:
			level = slog.LevelError
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz":
			level = slog.LevelDebug
		}
		attrs := []slog.Attr{
			slog.String("method", r.Method),
			slog.String("path", r.URL.Path),
			slog.String("route", route),
			slog.Int("status", sw.status),
			slog.Int64("bytes", sw.bytes),
			slog.Duration("duration", elapsed),
			slog.String("request_id", requestID(r.Context())),
		}
		if in.userID != 0 {
			attrs = append(attrs, slog.Int64("user", in.userID))
		}
		log.LogAttrs(r.Context(), level, "request", attrs...)
	})
}

// recoverPanics turns a panic of a handler into a 500 response and a log
// line with the stack, instead of a dropped connection.
// http.ErrAbortHandler keeps its meaning: abort the response silently.
func recoverPanics(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sw, ok := w.(*statusWriter)
		if !ok {
			sw = &statusWriter{ResponseWriter: w}
		}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if err, ok := v.(error); ok && errors.Is(err, http.ErrAbortHandler) {
				panic(v)
			}
			log.ErrorContext(r.Context(), "panic", "value", v, "request_id", requestID(r.Context()), "stack", string(debug.Stack()))
			if sw.status == 0 {
				_ = writeJSON(sw, http.StatusInternalServerError, errorBody{Error: errorJSON{
					Code: CodeInternal, Message: "internal error", RequestID: requestID(r.Context()),
				}})
			}
		}()
		next.ServeHTTP(sw, r)
	})
}

// withTimeout bounds the time a request may take: the database queries of
// the handler receive a context that ends after d.
func withTimeout(d time.Duration, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), d)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// clientIP returns the address of the client. Behind a reverse proxy
// (trustProxy), it is the last address of X-Forwarded-For, the one that the
// proxy added: the ones before come from the client and can be forged.
func clientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			last := xff[len(xff)-1]
			if i := strings.LastIndexByte(last, ','); i >= 0 {
				last = last[i+1:]
			}
			if ip := net.ParseIP(strings.TrimSpace(last)); ip != nil {
				return ip.String()
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// limit refuses the requests of a client that exceeds the rate of l, with
// 429 and a Retry-After header in seconds.
func limit(l *limiter, trustProxy bool, log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ok, wait := l.allow(clientIP(r, trustProxy))
		if !ok {
			secs := int((wait + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(max(secs, 1)))
			writeError(w, r, log, errorf(http.StatusTooManyRequests, CodeRateLimited, "too many requests, retry in %d s", max(secs, 1)))
			return
		}
		next.ServeHTTP(w, r)
	})
}

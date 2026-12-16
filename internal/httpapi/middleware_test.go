package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRequestID(t *testing.T) {
	log, _ := testLogger()
	h := New(nil, testConfig(), log).Handler()

	w := do(t, h, "GET", "/healthz", nil)
	if id := w.Header().Get("X-Request-ID"); len(id) != 26 {
		t.Errorf("generated X-Request-ID %q", id)
	}
	w = do(t, h, "GET", "/healthz", nil, "X-Request-ID", "proxy-42.a_b")
	if id := w.Header().Get("X-Request-ID"); id != "proxy-42.a_b" {
		t.Errorf("valid incoming ID replaced by %q", id)
	}
	for _, bad := range []string{"has space", strings.Repeat("x", 65), "nl\nx", "é"} {
		w = do(t, h, "GET", "/healthz", nil, "X-Request-ID", bad)
		if id := w.Header().Get("X-Request-ID"); id == bad || len(id) != 26 {
			t.Errorf("invalid incoming ID %q kept as %q", bad, id)
		}
	}
}

func TestNoRoute(t *testing.T) {
	log, _ := testLogger()
	h := New(nil, testConfig(), log).Handler()

	e := errorOf(t, do(t, h, "GET", "/nope", nil), http.StatusNotFound, CodeNotFound)
	if !strings.Contains(e.Message, "/nope") {
		t.Errorf("message %q", e.Message)
	}
	w := do(t, h, "DELETE", "/api/repos/1", nil)
	errorOf(t, w, http.StatusMethodNotAllowed, CodeMethodNotAllowed)
	if allow := w.Header().Get("Allow"); allow != "GET, HEAD" {
		t.Errorf("Allow %q", allow)
	}
}

func TestHealthz(t *testing.T) {
	log, logs := testLogger()
	h := New(nil, testConfig(), log).Handler()
	w := do(t, h, "GET", "/healthz", nil)
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	checkSchema(t, w.Body.Bytes(), "Health")
	if !strings.Contains(logs.String(), "level=DEBUG msg=request method=GET path=/healthz route=\"GET /healthz\" status=200") {
		t.Errorf("log line:\n%s", logs)
	}
}

func TestUnauthorized(t *testing.T) {
	log, _ := testLogger()
	h := New(nil, testConfig(), log).Handler()
	errorOf(t, do(t, h, "GET", "/api/me", nil), http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, do(t, h, "GET", "/api/repos", nil, "Cookie", SessionCookie+"="+strings.Repeat("x", 300)),
		http.StatusUnauthorized, CodeUnauthorized)
}

func TestCrossOrigin(t *testing.T) {
	log, _ := testLogger()
	h := New(nil, testConfig(), log).Handler()
	// Rejected before the session is even read.
	errorOf(t, do(t, h, "POST", "/api/logout", nil, "Sec-Fetch-Site", "cross-site"), http.StatusForbidden, CodeForbidden)
	errorOf(t, do(t, h, "PATCH", "/api/repos/1/settings", nil, "Origin", "https://evil.example", "Host", "bench.example.com"),
		http.StatusForbidden, CodeForbidden)
	// Same origin, or no browser headers: goes on to the session check.
	errorOf(t, do(t, h, "POST", "/api/logout", nil, "Sec-Fetch-Site", "same-origin"), http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, do(t, h, "POST", "/api/logout", nil), http.StatusUnauthorized, CodeUnauthorized)
}

func TestRecoverPanics(t *testing.T) {
	log, logs := testLogger()
	h := withRequestID(logRequests(log, nil, recoverPanics(log, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))))
	errorOf(t, do(t, h, "GET", "/x", nil), http.StatusInternalServerError, CodeInternal)
	if out := logs.String(); !strings.Contains(out, "msg=panic value=boom") || !strings.Contains(out, "stack=") ||
		!strings.Contains(out, "level=ERROR msg=request") {
		t.Errorf("logs:\n%s", out)
	}

	// After the status is sent, nothing more can be written.
	h = recoverPanics(log, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		panic("late")
	}))
	if w := do(t, h, "GET", "/x", nil); w.Code != http.StatusAccepted || w.Body.Len() != 0 {
		t.Errorf("late panic: %d %q", w.Code, w.Body)
	}

	// http.ErrAbortHandler goes on to the server, which drops the connection quietly.
	h = recoverPanics(log, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler { //nolint:errorlint // the exact value is the contract
			t.Errorf("recovered %v, want http.ErrAbortHandler", v)
		}
	}()
	do(t, h, "GET", "/x", nil)
}

func TestLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	l := newLimiter(2, 3) // 2 per second, bursts of 3
	l.now = func() time.Time { return now }
	for i := range 3 {
		if ok, _ := l.allow("a"); !ok {
			t.Fatalf("request %d of the burst refused", i+1)
		}
	}
	ok, wait := l.allow("a")
	if ok || wait != 500*time.Millisecond {
		t.Errorf("4th request: ok %v, wait %v; want refused, 500ms", ok, wait)
	}
	if ok, _ := l.allow("b"); !ok {
		t.Error("another client is limited too")
	}
	now = now.Add(500 * time.Millisecond)
	if ok, _ := l.allow("a"); !ok {
		t.Error("no token after 500ms")
	}
	if ok, _ := l.allow("a"); ok {
		t.Error("a second token after 500ms")
	}
	// Two minutes later, every bucket is full again: they are forgotten.
	now = now.Add(2 * time.Minute)
	l.allow("c")
	if len(l.buckets) != 1 {
		t.Errorf("%d buckets kept, want only c", len(l.buckets))
	}
}

func TestRateLimit(t *testing.T) {
	log, _ := testLogger()
	cfg := testConfig()
	cfg.RateLimit, cfg.RateBurst = 0.5, 2
	h := New(nil, cfg, log).Handler()
	for range 2 {
		if w := do(t, h, "GET", "/api/openapi.json", nil); w.Code != http.StatusOK {
			t.Fatalf("status %d", w.Code)
		}
	}
	w := do(t, h, "GET", "/api/openapi.json", nil)
	errorOf(t, w, http.StatusTooManyRequests, CodeRateLimited)
	if ra := w.Header().Get("Retry-After"); ra != "2" {
		t.Errorf("Retry-After %q, want 2", ra)
	}
	// Health checks are never limited.
	if w := do(t, h, "GET", "/healthz", nil); w.Code != http.StatusOK {
		t.Errorf("healthz: %d", w.Code)
	}
}

func TestClientIP(t *testing.T) {
	tests := []struct {
		remote, xff string
		trust       bool
		want        string
	}{
		{"192.0.2.1:1234", "", false, "192.0.2.1"},
		{"192.0.2.1:1234", "198.51.100.7", false, "192.0.2.1"},
		{"10.0.0.2:1234", "198.51.100.7", true, "198.51.100.7"},
		{"10.0.0.2:1234", "6.6.6.6, 198.51.100.7", true, "198.51.100.7"},
		{"10.0.0.2:1234", "not an ip", true, "10.0.0.2"},
		{"[2001:db8::1]:80", "", false, "2001:db8::1"},
	}
	for _, tt := range tests {
		r := httptest.NewRequestWithContext(t.Context(), "GET", "/", nil)
		r.RemoteAddr = tt.remote
		if tt.xff != "" {
			r.Header.Set("X-Forwarded-For", tt.xff)
		}
		if got := clientIP(r, tt.trust); got != tt.want {
			t.Errorf("clientIP(%s, %q, %v) = %s, want %s", tt.remote, tt.xff, tt.trust, got, tt.want)
		}
	}
}

func TestWithTimeout(t *testing.T) {
	var deadline time.Time
	h := withTimeout(3*time.Second, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		deadline, _ = r.Context().Deadline()
	}))
	do(t, h, "GET", "/", nil)
	if left := time.Until(deadline); left <= 2*time.Second || left > 3*time.Second {
		t.Errorf("deadline in %v, want about 3s", left)
	}
}

func TestAPIError(t *testing.T) {
	tests := []struct {
		err      error
		status   int
		internal bool
	}{
		{notFound("x"), http.StatusNotFound, false},
		{context.DeadlineExceeded, http.StatusServiceUnavailable, true},
		{errors.New("pq: secret detail"), http.StatusInternalServerError, true},
	}
	for _, tt := range tests {
		e, internal := apiError(tt.err)
		if e.Status != tt.status || internal != tt.internal {
			t.Errorf("apiError(%v) = %d %v", tt.err, e.Status, internal)
		}
		if strings.Contains(e.Message, "secret") {
			t.Errorf("internal detail leaked: %q", e.Message)
		}
	}
}

func TestNewHTTPServer(t *testing.T) {
	log, _ := testLogger()
	srv := NewHTTPServer(":0", http.NotFoundHandler(), log)
	if srv.ReadHeaderTimeout == 0 || srv.ReadTimeout == 0 || srv.WriteTimeout == 0 || srv.IdleTimeout == 0 || srv.MaxHeaderBytes == 0 {
		t.Errorf("a timeout or limit is missing: %+v", srv)
	}
}

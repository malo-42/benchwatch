package admin

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"runtime/debug"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const (
	// ReadyTimeout bounds one readiness check.
	ReadyTimeout = 2 * time.Second
	// ProbeTimeout bounds one call of Probe.
	ProbeTimeout = 5 * time.Second
	// shutdownTimeout is the time given to the requests in flight when the
	// server stops; a profile still being recorded is cut after it.
	shutdownTimeout = 5 * time.Second
	// writeTimeout bounds a response. net/http/pprof adds the duration of
	// a profile or a trace to it.
	writeTimeout = 2 * time.Minute
)

// NewRegistry returns a Prometheus registry that already holds the metrics
// of the Go runtime (go_*), of the process (process_*) and the version of
// the binary (go_build_info).
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(
		collectors.NewGoCollector(),
		collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}),
		collectors.NewBuildInfoCollector(),
	)
	return reg
}

// Ready reports whether the process can do its work: nil if it can, the
// reason otherwise. Its context ends after ReadyTimeout.
type Ready func(ctx context.Context) error

// Handler returns the handler of the admin server:
//
//	GET /metrics       the metrics of g, in the Prometheus text format
//	GET /debug/pprof/  the profiles of net/http/pprof
//	GET /healthz       200 while the process answers
//	GET /readyz        200 if ready returns nil within ReadyTimeout, 503 otherwise
//
// The health checks answer JSON: {"status":"ok"}, or
// {"status":"unavailable","error":"<reason>"}. A collector that fails does
// not hide the other metrics: its error is logged.
func Handler(g prometheus.Gatherer, ready Ready, log *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(g, promhttp.HandlerOpts{
		ErrorLog:      slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ErrorHandling: promhttp.ContinueOnError,
	}))
	// Index also serves the named profiles: heap, goroutine, allocs...
	mux.HandleFunc("GET /debug/pprof/", pprof.Index)
	mux.HandleFunc("GET /debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("GET /debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("GET /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("POST /debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("GET /debug/pprof/trace", pprof.Trace)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeStatus(w, nil)
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), ReadyTimeout)
		defer cancel()
		err := ready(ctx)
		if err != nil {
			log.WarnContext(r.Context(), "not ready", "err", err)
		}
		writeStatus(w, err)
	})
	return mux
}

// healthStatus is the body of the answer of a health check. A struct
// keeps its fields in this order, which the keys of a map would not.
type healthStatus struct {
	Status string `json:"status"`         // ok or unavailable
	Error  string `json:"error,omitzero"` // why it is unavailable
}

// writeStatus writes the answer of a health check: 200 if err is nil, 503
// with the reason otherwise.
func writeStatus(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	body := healthStatus{Status: "ok"}
	if err != nil {
		body = healthStatus{Status: "unavailable", Error: err.Error()}
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.MarshalWrite(w, body) // the client is gone: nothing to do
}

// Serve serves h on addr until ctx ends, then gives the requests in flight
// a few seconds to finish. It returns an error if addr cannot be listened
// on or if the server fails before ctx ends, nil after a normal stop.
func Serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) error {
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	log.Info("admin server listening", "addr", ln.Addr().String())
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       2 * time.Minute,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ln) }()
	select {
	case err := <-done:
		return fmt.Errorf("admin: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // a long profile: cut it
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("admin: %w", err)
	}
	return nil
}

// LocalURL returns the URL of path on the server of this machine that
// listens on addr. An address without a host, or on every interface, is
// reached through the loopback: ":8080" gives "http://127.0.0.1:8080".
func LocalURL(addr, path string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("admin: address %q: %w", addr, err)
	}
	switch host {
	case "", "0.0.0.0", "::":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + path, nil
}

// ErrUnhealthy is returned by Probe for an answer other than 200. It
// wraps the status.
var ErrUnhealthy = errors.New("admin: unhealthy")

// Probe asks url, a health check, and returns nil if it answers 200 within
// ProbeTimeout.
func Probe(ctx context.Context, url string) error {
	ctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("admin: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: %s answered %s", ErrUnhealthy, url, resp.Status)
	}
	return nil
}

// Version returns the version of the binary as go build stamped it: the
// tag of its commit (v1.0.0), a pseudo-version for a commit after a tag,
// or "(devel)" for a build without Git; and the first 12 characters of the
// commit, followed by "+dirty" if the working tree had uncommitted
// changes, or "unknown".
func Version() (version, commit string) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "(unknown)", "unknown"
	}
	return versionOf(info)
}

func versionOf(info *debug.BuildInfo) (version, commit string) {
	commit, dirty := "unknown", ""
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value[:min(12, len(s.Value))]
		case "vcs.modified":
			if s.Value == "true" {
				dirty = "+dirty"
			}
		}
	}
	if commit == "unknown" {
		dirty = ""
	}
	return info.Main.Version, commit + dirty
}

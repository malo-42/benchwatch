package admin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// failing is a collector whose every collection fails.
type failing struct{ desc *prometheus.Desc }

func (f failing) Describe(ch chan<- *prometheus.Desc) { ch <- f.desc }
func (f failing) Collect(ch chan<- prometheus.Metric) {
	ch <- prometheus.NewInvalidMetric(f.desc, errors.New("database unreachable"))
}

func get(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), method, path, nil))
	return w
}

func TestHandler(t *testing.T) {
	reg := NewRegistry()
	jobs := prometheus.NewCounter(prometheus.CounterOpts{Name: "test_jobs_total", Help: "Jobs."})
	reg.MustRegister(jobs, failing{prometheus.NewDesc("test_queue", "Queue.", nil, nil)})
	jobs.Inc()
	var logs bytes.Buffer
	var readyErr error
	var hadDeadline bool
	h := Handler(reg, func(ctx context.Context) error {
		_, hadDeadline = ctx.Deadline()
		return readyErr
	}, slog.New(slog.NewTextHandler(&logs, nil)))

	w := get(t, h, "GET", "/metrics")
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("metrics: %d %s", w.Code, w.Header().Get("Content-Type"))
	}
	for _, want := range []string{"test_jobs_total 1", "go_goroutines ", "go_build_info{", "process_"} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics without %q", want)
		}
	}
	if !strings.Contains(logs.String(), "database unreachable") {
		t.Errorf("the failed collector is not logged: %s", logs.String())
	}

	for _, path := range []string{"/debug/pprof/", "/debug/pprof/heap?debug=1", "/debug/pprof/goroutine?debug=1", "/debug/pprof/cmdline"} {
		if w := get(t, h, "GET", path); w.Code != http.StatusOK {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := get(t, h, "POST", "/metrics"); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /metrics: %d", w.Code)
	}

	if w := get(t, h, "GET", "/healthz"); w.Code != http.StatusOK || w.Body.String() != `{"status":"ok"}` {
		t.Errorf("healthz: %d %s", w.Code, w.Body)
	}
	if w := get(t, h, "GET", "/readyz"); w.Code != http.StatusOK || w.Body.String() != `{"status":"ok"}` || !hadDeadline {
		t.Errorf("readyz: %d %s, deadline %v", w.Code, w.Body, hadDeadline)
	}
	readyErr = errors.New("docker: unreachable")
	w = get(t, h, "GET", "/readyz")
	if w.Code != http.StatusServiceUnavailable || w.Body.String() != `{"status":"unavailable","error":"docker: unreachable"}` ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("readyz not ready: %d %s %v", w.Code, w.Body, w.Header())
	}
	if !strings.Contains(logs.String(), "not ready") {
		t.Errorf("not logged: %s", logs.String())
	}
}

// freeAddr returns a loopback address that nothing listens on.
func freeAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func TestServe(t *testing.T) {
	addr := freeAddr(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := Handler(NewRegistry(), func(context.Context) error { return nil }, log)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, addr, h, log) }()

	url, err := LocalURL(addr, "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for err = Probe(t.Context(), url); err != nil; err = Probe(t.Context(), url) {
		if time.Now().After(deadline) {
			t.Fatalf("the server never answered: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}

	// A second server cannot listen on the same address.
	if err := Serve(t.Context(), addr, h, log); err == nil {
		t.Error("Serve on a busy address = nil")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Serve after the end of ctx = %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Serve did not return")
	}
	if err := Probe(t.Context(), url); err == nil {
		t.Error("the server still answers")
	}
}

func TestLocalURL(t *testing.T) {
	for _, tt := range []struct{ addr, want string }{
		{":8080", "http://127.0.0.1:8080/readyz"},
		{"0.0.0.0:6060", "http://127.0.0.1:6060/readyz"},
		{"[::]:6061", "http://127.0.0.1:6061/readyz"},
		{"localhost:6060", "http://localhost:6060/readyz"},
		{"[::1]:6060", "http://[::1]:6060/readyz"},
		{"10.0.0.5:9000", "http://10.0.0.5:9000/readyz"},
	} {
		got, err := LocalURL(tt.addr, "/readyz")
		if err != nil || got != tt.want {
			t.Errorf("LocalURL(%q) = %q, %v; want %q", tt.addr, got, err, tt.want)
		}
	}
	if _, err := LocalURL("8080", "/readyz"); err == nil {
		t.Error("LocalURL without a port = nil error")
	}
}

func TestProbe(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	if err := Probe(t.Context(), srv.URL); err != nil {
		t.Errorf("Probe of a healthy server = %v", err)
	}
	status = http.StatusServiceUnavailable
	if err := Probe(t.Context(), srv.URL); !errors.Is(err, ErrUnhealthy) || !strings.Contains(err.Error(), "503") {
		t.Errorf("Probe of an unhealthy server = %v", err)
	}
	srv.Close()
	if err := Probe(t.Context(), srv.URL); err == nil || errors.Is(err, ErrUnhealthy) {
		t.Errorf("Probe of a stopped server = %v", err)
	}
}

func TestVersionOf(t *testing.T) {
	for _, tt := range []struct {
		name            string
		info            debug.BuildInfo
		version, commit string
	}{
		{"tag", debug.BuildInfo{Main: debug.Module{Version: "v1.0.0"}, Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef0123"}, {Key: "vcs.modified", Value: "false"},
		}}, "v1.0.0", "0123456789ab"},
		{"modified", debug.BuildInfo{Main: debug.Module{Version: "v1.0.1-0.20261216120000-0123456789ab+dirty"}, Settings: []debug.BuildSetting{
			{Key: "vcs.revision", Value: "0123456789abcdef0123"}, {Key: "vcs.modified", Value: "true"},
		}}, "v1.0.1-0.20261216120000-0123456789ab+dirty", "0123456789ab+dirty"},
		{"no git", debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
			{Key: "vcs.modified", Value: "true"},
		}}, "(devel)", "unknown"},
	} {
		v, c := versionOf(&tt.info)
		if v != tt.version || c != tt.commit {
			t.Errorf("%s: versionOf = %q, %q; want %q, %q", tt.name, v, c, tt.version, tt.commit)
		}
	}
	if v, c := Version(); v == "" || c == "" {
		t.Errorf("Version() = %q, %q", v, c)
	}
}

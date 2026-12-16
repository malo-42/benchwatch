package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/httpapi"
	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

// syncBuffer is a bytes.Buffer safe for the logger and the test.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestRunBadConfig(t *testing.T) {
	var stderr bytes.Buffer
	env := map[string]string{"BENCHWATCH_PUBLIC_URL": "bench.example.com"}
	code := run(t.Context(), nil, func(k string) string { return env[k] }, io.Discard, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "DATABASE_URL is required") || !strings.Contains(stderr.String(), "BENCHWATCH_PUBLIC_URL") {
		t.Errorf("run with a bad configuration = %d, %q; want 2 and every problem", code, stderr.String())
	}
}

func TestRunFlags(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://db/bw", "BENCHWATCH_ADDR": freeAddr(t)}
	getenv := func(k string) string { return env[k] }
	for _, tt := range []struct {
		args           []string
		code           int
		stdout, stderr string
	}{
		{[]string{"-version"}, 0, "api ", ""},
		{[]string{"-h"}, 0, "", "-healthcheck"},
		{[]string{"-nope"}, 2, "", "flag provided but not defined"},
		{[]string{"serve"}, 2, "", `unexpected argument "serve"`},
		{[]string{"-healthcheck"}, 1, "", "api: admin: "}, // nothing listens
	} {
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), tt.args, getenv, &stdout, &stderr)
		if code != tt.code || !strings.Contains(stdout.String(), tt.stdout) || !strings.Contains(stderr.String(), tt.stderr) {
			t.Errorf("api %q = %d, stdout %q, stderr %q; want %d, %q, %q", tt.args, code, stdout.String(), stderr.String(), tt.code, tt.stdout, tt.stderr)
		}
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

// openStream creates a user, a repository and a queued run in the
// database at dbURL, opens the event stream of the run on the API at base,
// and reads it in the background. The channel is closed when the stream
// ends.
func openStream(t *testing.T, base, dbURL string) <-chan struct{} {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := st.UpsertUser(ctx, store.UpsertUserParams{GitHubID: 1, Login: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	token, hash := httpapi.NewSessionToken()
	if err := st.CreateSession(ctx, store.CreateSessionParams{TokenHash: hash, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	repo, err := st.UpsertRepository(ctx, store.UpsertRepositoryParams{GitHubID: 1, Owner: "acme", Name: "parser", InstallationID: 1, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetRepositoryAccess(ctx, store.SetRepositoryAccessParams{UserID: u.ID, RepositoryID: repo.ID, Permission: "read"}); err != nil {
		t.Fatal(err)
	}
	base40 := strings.Repeat("a", 40)
	run, err := st.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: strings.Repeat("b", 40), BaseSHA: &base40})
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/api/runs/%d/events", base, run.ID), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: httpapi.SessionCookie, Value: token})
	resp, err := http.DefaultClient.Do(req) //nolint:bodyclose // readEvents closes it when the stream ends
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan string, 1)
	ended := make(chan struct{})
	go readEvents(resp.Body, first, ended)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("event stream: %d", resp.StatusCode)
	}
	select {
	case ev := <-first:
		if ev != "event: run" {
			t.Errorf("first event %q", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event on the stream")
	}
	return ended
}

// readEvents reads a stream until it ends, then closes body and ended. The
// first event line goes to first.
func readEvents(body io.ReadCloser, first chan<- string, ended chan<- struct{}) {
	defer close(ended)
	defer func() { _ = body.Close() }()
	sc := bufio.NewScanner(body)
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "event: ") {
			select {
			case first <- sc.Text():
			default:
			}
		}
	}
}

// TestServe starts the real API on a free port with a real PostgreSQL and
// a GitHub App, sends requests over TCP, then stops it like SIGTERM would.
func TestServe(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL":                     storetest.URL(t),
		"BENCHWATCH_ADDR":                  "127.0.0.1:0",
		"BENCHWATCH_PUBLIC_URL":            "https://bench.example",
		"BENCHWATCH_GITHUB_CLIENT_ID":      "Iv23test",
		"BENCHWATCH_GITHUB_CLIENT_SECRET":  "client secret",
		"BENCHWATCH_GITHUB_WEBHOOK_SECRET": "0123456789abcdef0123456789abcdef",
		"BENCHWATCH_ADMIN_ADDR":            "127.0.0.1:0",
	}
	ctx, stop := context.WithCancel(t.Context())
	var logs syncBuffer
	done := make(chan int)
	go func() { done <- run(ctx, nil, func(k string) string { return env[k] }, io.Discard, &logs) }()

	addr := regexp.MustCompile(`msg=listening addr=(\S+)`)
	adminAddr := regexp.MustCompile(`msg="admin server listening" addr=(\S+)`)
	var base, adminBase string
	for deadline := time.Now().Add(10 * time.Second); (base == "" || adminBase == "") && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := addr.FindStringSubmatch(logs.String()); m != nil {
			base = "http://" + m[1]
			env["BENCHWATCH_ADDR"] = m[1] // for -healthcheck
		}
		if m := adminAddr.FindStringSubmatch(logs.String()); m != nil {
			adminBase = "http://" + m[1]
		}
	}
	if base == "" || adminBase == "" {
		stop()
		t.Fatalf("the API did not start:\n%s", logs.String())
	}

	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var location string
	send := func(method, path, body string) (int, string) {
		t.Helper()
		url := path
		if !strings.HasPrefix(url, "http://") {
			url = base + path
		}
		req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-GitHub-Event", "ping")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		data, _ := io.ReadAll(resp.Body)
		location = resp.Header.Get("Location")
		return resp.StatusCode, string(data)
	}
	get := func(path string) (int, string) {
		t.Helper()
		return send("GET", path, "")
	}
	if code, body := get("/readyz"); code != http.StatusOK || !strings.Contains(body, `"database":"ok"`) {
		t.Errorf("readyz: %d %s", code, body)
	}
	if code, body := get("/api/me"); code != http.StatusUnauthorized || !strings.Contains(body, `"code":"unauthorized"`) {
		t.Errorf("me without a session: %d %s", code, body)
	}
	if code, _ := get("/auth/login"); code != http.StatusFound ||
		!strings.HasPrefix(location, "https://github.com/login/oauth/authorize?") || !strings.Contains(location, "client_id=Iv23test") ||
		!strings.Contains(location, "redirect_uri=https%3A%2F%2Fbench.example%2Fauth%2Fcallback") {
		t.Errorf("login: %d %s", code, location)
	}
	if code, body := send("POST", "/webhooks/github", `{"zen": "unsigned"}`); code != http.StatusUnauthorized || !strings.Contains(body, "invalid signature") {
		t.Errorf("unsigned webhook: %d %s", code, body)
	}
	if code, body := get("/runs/1"); code != http.StatusOK || !strings.Contains(body, `<main id="app"`) {
		t.Errorf("dashboard: %d %.200s", code, body)
	}
	if code, body := get("/api/nope"); code != http.StatusNotFound || !strings.Contains(body, `"code":"not_found"`) {
		t.Errorf("unknown API path: %d %s", code, body)
	}

	// The admin server: the health of the API, its metrics and profiles.
	if code, body := get(adminBase + "/readyz"); code != http.StatusOK || body != `{"status":"ok"}` {
		t.Errorf("admin readyz: %d %s", code, body)
	}
	code, body := get(adminBase + "/metrics")
	for _, want := range []string{`benchwatch_http_requests_total{code="401",route="GET /api/me"} 1`, `benchwatch_http_requests_total{code="200",route="web"} 1`,
		"benchwatch_event_streams 0", "go_goroutines ", "process_resident_memory_bytes "} {
		if code != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("admin metrics: %d, no %q", code, want)
		}
	}
	if code, _ := get(adminBase + "/debug/pprof/goroutine?debug=1"); code != http.StatusOK {
		t.Errorf("admin pprof: %d", code)
	}
	var stderr bytes.Buffer
	if code := run(t.Context(), []string{"-healthcheck"}, func(k string) string { return env[k] }, io.Discard, &stderr); code != 0 {
		t.Errorf("api -healthcheck = %d: %s", code, stderr.String())
	}

	// An open event stream does not hold the shutdown back.
	streamEnded := openStream(t, base, env["DATABASE_URL"])
	stop()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d, want 0:\n%s", code, logs.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the API did not stop: the event stream holds it")
	}
	select {
	case <-streamEnded:
	case <-time.After(5 * time.Second):
		t.Error("the event stream did not end")
	}
	for _, want := range []string{"msg=starting version=", "migrations applied", `msg="GitHub App" client_id=Iv23test webhook=https://bench.example/webhooks/github`, "msg=listening", "msg=request method=GET path=/api/me", "status=401", "shutting down", "server stopped"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %q in the logs:\n%s", want, logs.String())
		}
	}
}

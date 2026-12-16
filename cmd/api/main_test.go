package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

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
	code := run(t.Context(), func(k string) string { return env[k] }, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "DATABASE_URL is required") || !strings.Contains(stderr.String(), "BENCHWATCH_PUBLIC_URL") {
		t.Errorf("run with a bad configuration = %d, %q; want 2 and every problem", code, stderr.String())
	}
}

// TestServe starts the real API on a free port with a real PostgreSQL,
// sends requests over TCP, then stops it like SIGTERM would.
func TestServe(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL":    storetest.URL(t),
		"BENCHWATCH_ADDR": "127.0.0.1:0",
	}
	ctx, stop := context.WithCancel(t.Context())
	var logs syncBuffer
	done := make(chan int)
	go func() { done <- run(ctx, func(k string) string { return env[k] }, &logs) }()

	addr := regexp.MustCompile(`msg=listening addr=(\S+)`)
	var base string
	for deadline := time.Now().Add(10 * time.Second); base == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if m := addr.FindStringSubmatch(logs.String()); m != nil {
			base = "http://" + m[1]
		}
	}
	if base == "" {
		stop()
		t.Fatalf("the API did not start:\n%s", logs.String())
	}

	get := func(path string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if code, body := get("/readyz"); code != http.StatusOK || !strings.Contains(body, `"database":"ok"`) {
		t.Errorf("readyz: %d %s", code, body)
	}
	if code, body := get("/api/me"); code != http.StatusUnauthorized || !strings.Contains(body, `"code":"unauthorized"`) {
		t.Errorf("me without a session: %d %s", code, body)
	}

	stop()
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit code %d, want 0:\n%s", code, logs.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("the API did not stop")
	}
	for _, want := range []string{"migrations applied", "msg=listening", "msg=request method=GET path=/api/me", "status=401", "shutting down", "server stopped"} {
		if !strings.Contains(logs.String(), want) {
			t.Errorf("no %q in the logs:\n%s", want, logs.String())
		}
	}
}

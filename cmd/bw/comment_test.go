package main

import (
	"bytes"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/malo-42/benchwatch/internal/github"
)

// commentEnv writes a report and a GitHub event, and sets the variables
// of GitHub Actions. It returns the path of the report.
func commentEnv(t *testing.T, apiURL, event string) string {
	t.Helper()
	dir := t.TempDir()
	report := filepath.Join(dir, "bw.md")
	eventPath := filepath.Join(dir, "event.json")
	if err := os.WriteFile(report, []byte("## benchwatch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eventPath, []byte(event), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_TOKEN", "secret")
	t.Setenv("GITHUB_REPOSITORY", "o/r")
	t.Setenv("GITHUB_EVENT_PATH", eventPath)
	t.Setenv("GITHUB_API_URL", apiURL)
	return report
}

func TestCommentPublishes(t *testing.T) {
	var (
		mu       sync.Mutex
		requests []string
		posted   string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, "[]")
		case http.MethodPost:
			var in struct {
				Body string `json:"body"`
			}
			data, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(data, &in)
			posted = in.Body
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":42,"body":"x","html_url":"https://github.com/o/r/pull/7#issuecomment-42"}`)
		}
	}))
	defer srv.Close()

	file := commentEnv(t, srv.URL, `{"action":"synchronize","number":7}`)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"comment", "-file", file}, &stdout, &stderr)
	if code != 0 || stdout.String() != "https://github.com/o/r/pull/7#issuecomment-42\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"GET /repos/o/r/issues/7/comments", "POST /repos/o/r/issues/7/comments"}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %q, want %q", requests, want)
	}
	if posted != github.Marker+"\n## benchwatch\n" {
		t.Errorf("posted body = %q", posted)
	}
}

func TestCommentErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
	}))
	defer srv.Close()

	tests := []struct {
		name  string
		args  []string
		event string
		unset string
		want  string
	}{
		{"no file", nil, `{"number":7}`, "", "bw: -file is required\n"},
		{"no token", []string{"-file", "FILE"}, `{"number":7}`, "GITHUB_TOKEN", "bw: variable GITHUB_TOKEN is not set\n"},
		{"no repository", []string{"-file", "FILE"}, `{"number":7}`, "GITHUB_REPOSITORY", "bw: variable GITHUB_REPOSITORY is not set\n"},
		{"push event", []string{"-file", "FILE"}, `{"ref":"refs/heads/main"}`, "", "bw: the event is not a pull request\n"},
		{"forbidden", []string{"-file", "FILE"}, `{"number":7}`, "", "bw: github: unexpected API response: GET /repos/o/r/issues/7/comments: 403"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := commentEnv(t, srv.URL, tt.event)
			if tt.unset != "" {
				t.Setenv(tt.unset, "")
			}
			args := make([]string, len(tt.args))
			for i, a := range tt.args {
				args[i] = strings.ReplaceAll(a, "FILE", file)
			}
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), append([]string{"comment"}, args...), &stdout, &stderr)
			if code != 2 || stdout.Len() != 0 || !strings.HasPrefix(stderr.String(), tt.want) {
				t.Errorf("code %d, stdout %q, stderr %q; want 2 and %q", code, stdout.String(), stderr.String(), tt.want)
			}
		})
	}
}

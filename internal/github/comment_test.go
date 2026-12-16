package github

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// fakeGitHub serves the comments of one pull request and records the
// requests it receives.
type fakeGitHub struct {
	t        *testing.T
	mu       sync.Mutex
	comments []Comment
	requests []string
	posted   string
	patched  int64
	status   int // if not 0, every request answers this status
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
	if r.Header.Get("Authorization") != "Bearer secret" ||
		r.Header.Get("Accept") != "application/vnd.github+json" ||
		r.Header.Get("X-GitHub-Api-Version") != APIVersion {
		f.t.Errorf("missing headers in %s %s: %v", r.Method, r.URL, r.Header)
	}
	if f.status != 0 {
		http.Error(w, `{"message":"Resource not accessible by integration"}`, f.status)
		return
	}
	var in struct {
		Body string `json:"body"`
	}
	if r.Body != nil && r.Method != http.MethodGet {
		data, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(data, &in); err != nil {
			f.t.Errorf("bad JSON body: %v", err)
		}
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/repos/o/r/issues/7/comments":
		var page int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		start := min((page-1)*100, len(f.comments))
		end := min(start+100, len(f.comments))
		_ = json.MarshalWrite(w, f.comments[start:end])
	case r.Method == http.MethodPost && r.URL.Path == "/repos/o/r/issues/7/comments":
		f.posted = in.Body
		w.WriteHeader(http.StatusCreated)
		_ = json.MarshalWrite(w, Comment{ID: 999, Body: in.Body, HTMLURL: "https://github.com/o/r/pull/7#issuecomment-999"})
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/repos/o/r/issues/comments/"):
		_, _ = fmt.Sscan(strings.TrimPrefix(r.URL.Path, "/repos/o/r/issues/comments/"), &f.patched)
		_ = json.MarshalWrite(w, Comment{ID: f.patched, Body: in.Body, HTMLURL: "https://github.com/o/r/pull/7#updated"})
	default:
		http.NotFound(w, r)
	}
}

func newFake(t *testing.T, comments []Comment) (*fakeGitHub, *Client) {
	f := &fakeGitHub{t: t, comments: comments}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &Client{BaseURL: srv.URL, Token: "secret", HTTP: srv.Client()}
}

func TestUpsertCommentCreates(t *testing.T) {
	f, c := newFake(t, []Comment{{ID: 1, Body: "LGTM"}})
	got, err := c.UpsertComment(t.Context(), "o/r", 7, "## benchwatch")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != 999 || got.HTMLURL == "" {
		t.Errorf("comment = %+v", got)
	}
	if f.posted != Marker+"\n## benchwatch" {
		t.Errorf("posted body = %q", f.posted)
	}
	want := []string{"GET /repos/o/r/issues/7/comments?per_page=100&page=1", "POST /repos/o/r/issues/7/comments"}
	if strings.Join(f.requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests =\n%s", strings.Join(f.requests, "\n"))
	}
}

func TestUpsertCommentUpdatesOnSecondPage(t *testing.T) {
	var comments []Comment
	for i := range 100 {
		comments = append(comments, Comment{ID: int64(i + 1), Body: "comment"})
	}
	comments = append(comments,
		Comment{ID: 4242, Body: Marker + "\nold report"},
		Comment{ID: 4243, Body: Marker + "\nduplicate"},
	)
	f, c := newFake(t, comments)
	got, err := c.UpsertComment(t.Context(), "o/r", 7, "new report")
	if err != nil {
		t.Fatal(err)
	}
	if f.patched != 4242 || got.ID != 4242 || f.posted != "" {
		t.Errorf("patched %d, got %+v, posted %q", f.patched, got, f.posted)
	}
	if len(f.requests) != 3 || !strings.HasSuffix(f.requests[1], "page=2") {
		t.Errorf("requests = %v", f.requests)
	}
}

func TestUpsertCommentError(t *testing.T) {
	f, c := newFake(t, nil)
	f.status = http.StatusForbidden
	_, err := c.UpsertComment(t.Context(), "o/r", 7, "x")
	if !errors.Is(err, ErrAPI) {
		t.Fatalf("err = %v, want ErrAPI", err)
	}
	want := "github: unexpected API response: GET /repos/o/r/issues/7/comments: 403 "
	if !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "Resource not accessible") {
		t.Errorf("message = %q", err)
	}
}

func TestErrorBodyIsLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, strings.Repeat("x", 10000), http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "secret"}
	_, err := c.UpsertComment(t.Context(), "o/r", 7, "x")
	if !errors.Is(err, ErrAPI) || len(err.Error()) > 700 {
		t.Errorf("err = %.100v… (%d bytes)", err, len(err.Error()))
	}
}

func TestAPIError(t *testing.T) {
	f, c := newFake(t, nil)
	f.status = http.StatusNotFound
	_, err := c.UpsertComment(t.Context(), "o/r", 7, "x")
	apiErr, ok := errors.AsType[*APIError](err)
	if !ok || apiErr.Status != http.StatusNotFound || apiErr.Method != http.MethodGet ||
		apiErr.Route != "/repos/o/r/issues/7/comments" {
		t.Fatalf("err = %#v", err)
	}
}

package github

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// recorder answers every request with a fixed status and body, and keeps
// the last request.
type recorder struct {
	status       int
	body         string
	method, path string
	got          map[string]any
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.method, rec.path = r.Method, r.URL.Path
	rec.got = nil
	if data, _ := io.ReadAll(r.Body); len(data) > 0 {
		_ = json.Unmarshal(data, &rec.got)
	}
	w.WriteHeader(rec.status)
	_, _ = io.WriteString(w, rec.body)
}

func newRecorder(t *testing.T, status int, body string) (*recorder, *Client) {
	rec := &recorder{status: status, body: body}
	srv := httptest.NewServer(rec)
	t.Cleanup(srv.Close)
	return rec, &Client{BaseURL: srv.URL, Token: "ghs_x", HTTP: srv.Client()}
}

func TestCreateCheckRun(t *testing.T) {
	rec, c := newRecorder(t, http.StatusCreated, `{"id": 4, "head_sha": "ce587453ced02b1526dfb4cb910479d431683101", "conclusion": null}`)
	started := time.Date(2026, 12, 16, 10, 30, 15, 123456789, time.FixedZone("CET", 3600))
	id, err := c.CreateCheckRun(t.Context(), "acme/parser", CheckRun{
		Name: "benchwatch", HeadSHA: "ce587453ced02b1526dfb4cb910479d431683101", ExternalID: "12",
		Status: CheckInProgress, StartedAt: &started,
		Output: CheckOutput{Title: "Measuring", Summary: "10 rounds"},
	})
	if err != nil || id != 4 {
		t.Fatalf("id %d, err %v", id, err)
	}
	if rec.method != http.MethodPost || rec.path != "/repos/acme/parser/check-runs" {
		t.Errorf("request %s %s", rec.method, rec.path)
	}
	want := map[string]any{
		"name": "benchwatch", "head_sha": "ce587453ced02b1526dfb4cb910479d431683101", "external_id": "12",
		"status": "in_progress", "started_at": "2026-12-16T09:30:15Z",
		"output": map[string]any{"title": "Measuring", "summary": "10 rounds"},
	}
	if !jsonEqual(rec.got, want) {
		t.Errorf("body = %v\nwant   %v", rec.got, want)
	}
}

func TestUpdateCheckRun(t *testing.T) {
	rec, c := newRecorder(t, http.StatusOK, `{"id": 4}`)
	done := time.Date(2026, 12, 16, 9, 40, 0, 0, time.UTC)
	err := c.UpdateCheckRun(t.Context(), "acme/parser", 4, CheckRun{
		Name: "benchwatch", HeadSHA: "ce587453ced02b1526dfb4cb910479d431683101",
		Conclusion: ConclusionFailure, CompletedAt: &done,
		Output: CheckOutput{Title: "1 regression", Summary: "## benchwatch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec.method != http.MethodPatch || rec.path != "/repos/acme/parser/check-runs/4" {
		t.Errorf("request %s %s", rec.method, rec.path)
	}
	want := map[string]any{
		"name": "benchwatch", "conclusion": "failure", "completed_at": "2026-12-16T09:40:00Z",
		"output": map[string]any{"title": "1 regression", "summary": "## benchwatch"},
	}
	if !jsonEqual(rec.got, want) {
		t.Errorf("body = %v\nwant   %v", rec.got, want)
	}

	rec.status = http.StatusUnprocessableEntity
	if err := c.UpdateCheckRun(t.Context(), "acme/parser", 4, CheckRun{Name: "benchwatch"}); err == nil {
		t.Error("422: no error")
	}
}

func TestPermission(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   string
		fails  bool
	}{
		{http.StatusOK, `{"permission": "write", "role_name": "maintain", "user": {"login": "octo cat"}}`, PermissionWrite, false},
		{http.StatusOK, `{"permission": "read", "role_name": "triage"}`, PermissionRead, false},
		{http.StatusNotFound, `{"message": "Not Found"}`, PermissionNone, false},
		{http.StatusForbidden, `{"message": "Resource not accessible by integration"}`, "", true},
	} {
		rec, c := newRecorder(t, tc.status, tc.body)
		got, err := c.Permission(t.Context(), "acme/parser", "octo cat")
		if got != tc.want || (err != nil) != tc.fails {
			t.Errorf("%d: got %q, %v", tc.status, got, err)
		}
		if rec.path != "/repos/acme/parser/collaborators/octo cat/permission" {
			t.Errorf("path = %s", rec.path)
		}
	}
}

// jsonEqual compares two decoded JSON values.
func jsonEqual(a, b any) bool {
	x, err1 := json.Marshal(a, json.Deterministic(true))
	y, err2 := json.Marshal(b, json.Deterministic(true))
	return err1 == nil && err2 == nil && string(x) == string(y)
}

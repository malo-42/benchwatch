package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

// fakeGitHubAPI serves the check runs, the comments and the permissions
// of the repository acme/parser, and records the requests.
type fakeGitHubAPI struct {
	mu            sync.Mutex
	requests      []string
	checks        map[int64]map[string]any // the last body sent for each check run
	nextID        int64
	comments      []github.Comment
	commentStatus int           // if not 0, the comment endpoints answer it
	permission    string        // of every user
	createDelay   time.Duration // before a check run is created
}

func (f *fakeGitHubAPI) handler() http.Handler {
	mux := http.NewServeMux()
	body := func(r *http.Request) map[string]any {
		var m map[string]any
		data, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(data, &m)
		return m
	}
	mux.HandleFunc("POST /repos/acme/parser/check-runs", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(f.createDelay)
		f.nextID++
		f.checks[f.nextID] = body(r)
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"id": %d}`, f.nextID)
	})
	mux.HandleFunc("PATCH /repos/acme/parser/check-runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		f.checks[id] = body(r)
		_, _ = fmt.Fprintf(w, `{"id": %d}`, id)
	})
	mux.HandleFunc("GET /repos/acme/parser/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		if f.commentStatus != 0 {
			w.WriteHeader(f.commentStatus)
			return
		}
		_ = json.MarshalWrite(w, f.comments)
	})
	mux.HandleFunc("POST /repos/acme/parser/issues/7/comments", func(w http.ResponseWriter, r *http.Request) {
		c := github.Comment{ID: int64(100 + len(f.comments)), Body: body(r)["body"].(string)}
		f.comments = append(f.comments, c)
		w.WriteHeader(http.StatusCreated)
		_ = json.MarshalWrite(w, c)
	})
	mux.HandleFunc("PATCH /repos/acme/parser/issues/comments/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		for i := range f.comments {
			if f.comments[i].ID == id {
				f.comments[i].Body = body(r)["body"].(string)
				_ = json.MarshalWrite(w, f.comments[i])
				return
			}
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /repos/acme/parser/collaborators/{login}/permission", func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"permission": %q}`, f.permission)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.Path)
		mux.ServeHTTP(w, r)
	})
}

// take returns the requests received since the last call.
func (f *fakeGitHubAPI) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.requests
	f.requests = nil
	return r
}

type publishFixture struct {
	s    *store.Store
	p    *Publisher
	gh   *fakeGitHubAPI
	repo store.Repository
}

func newPublishFixture(t *testing.T) *publishFixture {
	t.Helper()
	s := storetest.New(t)
	repo, err := s.UpsertRepository(t.Context(), store.UpsertRepositoryParams{GitHubID: 7, Owner: "acme", Name: "parser", InstallationID: 5150, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	gh := &fakeGitHubAPI{checks: make(map[int64]map[string]any), permission: "write"}
	srv := httptest.NewServer(gh.handler())
	t.Cleanup(srv.Close)
	p := &Publisher{
		Store: s,
		Installation: func(_ context.Context, id int64) (*github.Client, error) {
			if id != 5150 {
				return nil, fmt.Errorf("installation %d", id)
			}
			return &github.Client{BaseURL: srv.URL, Token: "ghs_test", HTTP: srv.Client()}, nil
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return &publishFixture{s: s, p: p, gh: gh, repo: repo}
}

func (f *publishFixture) newRun(t *testing.T, commit byte, pr int32) store.Run {
	t.Helper()
	base := strings.Repeat("b", 40)
	run, err := f.s.CreateRun(t.Context(), store.CreateRunParams{RepositoryID: f.repo.ID, CommitSHA: strings.Repeat(string(commit), 40), BaseSHA: &base, PRNumber: &pr})
	if err != nil {
		t.Fatal(err)
	}
	return run
}

// finish stores the comparisons of a done run: one regression with three
// causes, one improvement, one without change.
func (f *publishFixture) finish(t *testing.T, run store.Run) {
	t.Helper()
	ctx := t.Context()
	if _, err := f.s.StartRun(ctx, store.StartRunParams{ID: run.ID, GoVersion: "go1.27.4"}); err != nil && !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	now := time.Now()
	baseRun, err := f.s.RecordRun(ctx, store.RecordRunParams{RepositoryID: f.repo.ID, CommitSHA: *run.BaseSHA, GoVersion: "go1.27.4", StartedAt: &now})
	if err != nil {
		t.Fatal(err)
	}
	pct := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		bench, verdict string
		delta          float64
		findings       []store.InsertFindingsParams
	}{
		{"ParseKV-8", "regression", 18, []store.InsertFindingsParams{
			{Kind: "compiler", File: "kv.go", Line: 42, Function: "ParseKV", Detail: "key escapes to heap", Score: 0.9},
			{Kind: "profile", Function: "strings.genSplit", Detail: "61% in strings.genSplit (22% before)", Score: 0.5},
		}},
		{"Encode-8", "improvement", -12, nil},
		{"Decode-8", "~", 0.4, nil},
	} {
		_, err := f.s.SaveComparison(ctx, store.CreateComparisonParams{
			HeadRunID: run.ID, BaseRunID: baseRun.ID, Package: "github.com/acme/parser", Benchmark: c.bench, Unit: "ns/op",
			BaseMedian: 100, HeadMedian: 100 + c.delta, DeltaPct: pct(c.delta), PValue: pct(0.002), Verdict: c.verdict,
		}, c.findings)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "done"}); err != nil {
		t.Fatal(err)
	}
}

func (f *publishFixture) publish(t *testing.T, runID int64) error {
	t.Helper()
	return f.p.Handle(t.Context(), store.Job{Kind: queue.KindPublish, Payload: []byte(fmt.Sprintf(`{"run_id": %d}`, runID))})
}

func (f *publishFixture) check(id int64) map[string]any {
	f.gh.mu.Lock()
	defer f.gh.mu.Unlock()
	return f.gh.checks[id]
}

func title(check map[string]any) string {
	out, _ := check["output"].(map[string]any)
	s, _ := out["title"].(string)
	return s
}

func summary(check map[string]any) string {
	out, _ := check["output"].(map[string]any)
	s, _ := out["summary"].(string)
	return s
}

func wantRequests(t *testing.T, got []string, want ...string) {
	t.Helper()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestPublishLifecycle(t *testing.T) {
	f := newPublishFixture(t)
	f.p.PublicURL = "https://bench.example"
	ctx := t.Context()
	run := f.newRun(t, 'a', 7)
	details := fmt.Sprintf("https://bench.example/runs/%d", run.ID)

	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(), "POST /repos/acme/parser/check-runs")
	c := f.check(1)
	if c["status"] != "queued" || c["head_sha"] != run.CommitSHA || c["name"] != "benchwatch" || c["external_id"] != fmt.Sprint(run.ID) ||
		title(c) != "Queued" || c["details_url"] != details {
		t.Errorf("queued check = %v", c)
	}

	// Nothing changed: nothing is sent.
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take())

	if _, err := f.s.StartRun(ctx, store.StartRunParams{ID: run.ID, GoVersion: "go1.27.4"}); err != nil {
		t.Fatal(err)
	}
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(), "PATCH /repos/acme/parser/check-runs/1")
	if c := f.check(1); c["status"] != "in_progress" || c["started_at"] == nil || c["head_sha"] != nil || title(c) != "Measuring" {
		t.Errorf("running check = %v", c)
	}

	f.finish(t, run)
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(),
		"PATCH /repos/acme/parser/check-runs/1",
		"GET /repos/acme/parser/issues/7/comments",
		"POST /repos/acme/parser/issues/7/comments")
	c = f.check(1)
	if c["conclusion"] != "failure" || c["completed_at"] == nil || title(c) != "1 regression, 1 improvement" {
		t.Errorf("done check = %v", c)
	}
	for _, want := range []string{"| **regression** | `ParseKV-8` | ns/op | 100 | 118 | +18.0% | 0.002 |", "`kv.go:42` · key escapes to heap", "1 comparison without a significant difference is not shown."} {
		if !strings.Contains(summary(c), want) {
			t.Errorf("summary does not contain %q:\n%s", want, summary(c))
		}
	}
	if len(f.gh.comments) != 1 || !strings.HasPrefix(f.gh.comments[0].Body, github.Marker+"\n## benchwatch\n\n**1 regression, 1 improvement**") ||
		!strings.HasSuffix(f.gh.comments[0].Body, "<sub>Updated for each new commit of the pull request · [details]("+details+")</sub>\n") {
		t.Errorf("comments = %+v", f.gh.comments)
	}
	if c["details_url"] != details {
		t.Errorf("details_url %v", c["details_url"])
	}
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take())

	// A new commit: a new check run, the same comment.
	next := f.newRun(t, 'c', 7)
	f.finish(t, next)
	if err := f.publish(t, next.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(),
		"POST /repos/acme/parser/check-runs",
		"GET /repos/acme/parser/issues/7/comments",
		"PATCH /repos/acme/parser/issues/comments/100")
	if !strings.Contains(f.gh.comments[0].Body, "`ccccccc` against `bbbbbbb`") {
		t.Errorf("comment not updated: %s", f.gh.comments[0].Body)
	}
}

func TestPublishOlderRunKeepsTheComment(t *testing.T) {
	f := newPublishFixture(t)
	older, newer := f.newRun(t, 'a', 7), f.newRun(t, 'c', 7)
	f.finish(t, older)
	f.finish(t, newer)
	if err := f.publish(t, newer.ID); err != nil {
		t.Fatal(err)
	}
	f.gh.take()
	if err := f.publish(t, older.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(), "POST /repos/acme/parser/check-runs")
	if !strings.Contains(f.gh.comments[0].Body, "`ccccccc`") {
		t.Errorf("the comment shows an older run: %s", f.gh.comments[0].Body)
	}
}

func TestPublishCommentFailure(t *testing.T) {
	f := newPublishFixture(t)
	run := f.newRun(t, 'a', 7)
	f.finish(t, run)
	f.gh.commentStatus = http.StatusBadGateway
	if err := f.publish(t, run.ID); err == nil {
		t.Fatal("comment failed: err = nil")
	}
	wantRequests(t, f.gh.take(), "POST /repos/acme/parser/check-runs", "GET /repos/acme/parser/issues/7/comments")

	// The next attempt updates the check run it created, and comments.
	f.gh.commentStatus = 0
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take(),
		"PATCH /repos/acme/parser/check-runs/1",
		"GET /repos/acme/parser/issues/7/comments",
		"POST /repos/acme/parser/issues/7/comments")
}

func TestPublishStates(t *testing.T) {
	f := newPublishFixture(t)
	ctx := t.Context()
	base, pr := strings.Repeat("b", 40), int32(7)

	waiting, err := f.s.CreateWaitingRun(ctx, store.CreateWaitingRunParams{RepositoryID: f.repo.ID, CommitSHA: strings.Repeat("a", 40), BaseSHA: &base, PRNumber: &pr})
	if err != nil {
		t.Fatal(err)
	}
	failed := f.newRun(t, 'c', 7)
	if _, err := f.s.FinishRun(ctx, store.FinishRunParams{ID: failed.ID, Status: "failed", Error: "sum.go:3: undefined: u\n```"}); err != nil {
		t.Fatal(err)
	}
	cancelled := f.newRun(t, 'd', 8)
	if _, err := f.s.CancelRuns(ctx, store.CancelRunsParams{RepositoryID: f.repo.ID, PRNumber: new(int32(8)), Reason: "the pull request was closed"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		run                       store.Run
		status, conclusion, title string
		inSummary                 string
	}{
		{waiting, "queued", "", "Waiting for approval", "`benchwatch:run`"},
		{failed, "", "neutral", "Could not measure", "````\nsum.go:3: undefined: u\n```\n````"},
		{cancelled, "", "cancelled", "Cancelled", "Not measured: the pull request was closed."},
	} {
		if err := f.publish(t, tc.run.ID); err != nil {
			t.Fatal(err)
		}
		c := f.check(f.gh.nextID)
		if c["status"] != nilIfEmpty(tc.status) || c["conclusion"] != nilIfEmpty(tc.conclusion) || title(c) != tc.title ||
			!strings.Contains(summary(c), tc.inSummary) {
			t.Errorf("run %s: check = %v", tc.run.Status, c)
		}
	}
	if len(f.gh.comments) != 0 {
		t.Errorf("comments = %+v, want none before a run is done", f.gh.comments)
	}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func TestPublishWithoutApp(t *testing.T) {
	f := newPublishFixture(t)
	f.p.Installation = nil
	run := f.newRun(t, 'a', 7)
	if err := f.publish(t, run.ID); err != nil {
		t.Fatal(err)
	}
	wantRequests(t, f.gh.take())
	if err := f.publish(t, 999999); err != nil {
		t.Errorf("unknown run: %v", err)
	}
}

func TestPublishConcurrently(t *testing.T) {
	f := newPublishFixture(t)
	f.gh.createDelay = 200 * time.Millisecond
	run := f.newRun(t, 'a', 7)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			if err := f.publish(t, run.ID); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	wantRequests(t, f.gh.take(), "POST /repos/acme/parser/check-runs")
}

func TestApprove(t *testing.T) {
	f := newPublishFixture(t)
	ctx := t.Context()
	base, pr := strings.Repeat("b", 40), int32(7)
	waiting, err := f.s.CreateWaitingRun(ctx, store.CreateWaitingRunParams{RepositoryID: f.repo.ID, CommitSHA: strings.Repeat("a", 40), BaseSHA: &base, PRNumber: &pr})
	if err != nil {
		t.Fatal(err)
	}
	approve := func(login string) error {
		return f.p.Handle(ctx, store.Job{Kind: queue.KindApprove, Payload: []byte(fmt.Sprintf(`{"run_id": %d, "login": %q}`, waiting.ID, login))})
	}
	jobs := func() []string {
		rows, err := f.s.Pool().Query(ctx, "SELECT kind || ' ' || payload::text FROM jobs ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}

	f.gh.permission = "read" // the triage role, for example
	if err := approve("triager"); err != nil {
		t.Fatal(err)
	}
	if run, _ := f.s.GetRun(ctx, waiting.ID); run.Status != "waiting" || len(jobs()) != 0 {
		t.Errorf("approved by a reader: run %s, jobs %v", run.Status, jobs())
	}
	wantRequests(t, f.gh.take(), "GET /repos/acme/parser/collaborators/triager/permission")

	f.gh.permission = "write"
	if err := approve("maintainer"); err != nil {
		t.Fatal(err)
	}
	if run, _ := f.s.GetRun(ctx, waiting.ID); run.Status != "queued" {
		t.Errorf("approved by a writer: run %s", run.Status)
	}
	want := []string{
		fmt.Sprintf(`measure {"run_id": %d, "merge_base": true}`, waiting.ID),
		fmt.Sprintf(`publish {"run_id": %d}`, waiting.ID),
	}
	if strings.Join(jobs(), "\n") != strings.Join(want, "\n") {
		t.Errorf("jobs = %v, want %v", jobs(), want)
	}

	// Approved twice: nothing more.
	if err := approve("maintainer"); err != nil || len(jobs()) != 2 {
		t.Errorf("second approval: %v, jobs %v", err, jobs())
	}
	f.p.Installation = nil
	if err := approve("maintainer"); !errors.Is(err, queue.ErrPermanent) {
		t.Errorf("without an App: err = %v, want a permanent failure", err)
	}
}

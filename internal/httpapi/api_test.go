package httpapi

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

// fixture is a database with two users, four repositories, a history of
// measurements and a pull request run with its verdicts.
type fixture struct {
	t            *testing.T
	st           *store.Store
	srv          *Server
	h            http.Handler
	reg          *prometheus.Registry // the metrics of srv
	alice, bob   string               // session tokens
	expired      string
	parser       store.Repository // alice admin, bob read
	encoder      store.Repository // alice read
	alpha        store.Repository // alice write
	hidden       store.Repository // nobody
	history      []store.Run      // runs of parser on its default branch, oldest first
	pr, hiddenPR store.Run
	regression   store.Comparison
	hiddenCmp    store.Comparison
}

func sha(c byte) string { return strings.Repeat(string(c), 40) }

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st := storetest.New(t)
	ctx := t.Context()
	f := &fixture{t: t, st: st}
	log, _ := testLogger()
	cfg := testConfig()
	f.reg = prometheus.NewRegistry()
	cfg.Metrics = f.reg
	f.srv = New(st, cfg, log)
	f.h = f.srv.Handler()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	alice, err := st.UpsertUser(ctx, store.UpsertUserParams{GitHubID: 1, Login: "alice", Name: "Alice", AvatarURL: "https://avatars.example/1"})
	must(err)
	bob, err := st.UpsertUser(ctx, store.UpsertUserParams{GitHubID: 2, Login: "bob"})
	must(err)
	session := func(u store.User) string {
		token, hash := NewSessionToken()
		must(st.CreateSession(ctx, store.CreateSessionParams{TokenHash: hash, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}))
		return token
	}
	f.alice, f.bob = session(alice), session(bob)
	f.expired = "expired-token"
	_, err = st.Pool().Exec(ctx, `INSERT INTO sessions (token_hash, user_id, created_at, expires_at)
		VALUES ($1, $2, now() - interval '2 hours', now() - interval '1 hour')`, hashToken(f.expired), alice.ID)
	must(err)

	repo := func(id int64, owner, name string) store.Repository {
		r, err := st.UpsertRepository(ctx, store.UpsertRepositoryParams{GitHubID: id, Owner: owner, Name: name, InstallationID: 9, DefaultBranch: "main"})
		must(err)
		return r
	}
	f.parser, f.encoder, f.alpha, f.hidden = repo(101, "acme", "Parser"), repo(102, "acme", "encoder"), repo(103, "Acme", "alpha"), repo(104, "zed", "hidden")
	grant := func(u store.User, r store.Repository, p string) {
		must(st.SetRepositoryAccess(ctx, store.SetRepositoryAccessParams{UserID: u.ID, RepositoryID: r.ID, Permission: p}))
	}
	grant(alice, f.parser, PermissionAdmin)
	grant(alice, f.encoder, PermissionRead)
	grant(alice, f.alpha, PermissionWrite)
	grant(bob, f.parser, PermissionRead)

	// History of parser: three runs on main.
	samples := func(run store.Run, pkg, bench string, ns []float64, mem bool) {
		var rows []store.InsertSamplesParams
		for i, v := range ns {
			s := store.InsertSamplesParams{RunID: run.ID, Package: pkg, Benchmark: bench, Iteration: int32(i), NsPerOp: v}
			if mem {
				s.BytesPerOp, s.AllocsPerOp = new(float64(16*(i+1))), new(2.0)
			}
			rows = append(rows, s)
		}
		_, err := st.InsertSamples(ctx, rows)
		must(err)
	}
	for i, c := range []byte{'a', 'b', 'c'} {
		run, err := st.RecordRun(ctx, store.RecordRunParams{RepositoryID: f.parser.ID, CommitSHA: sha(c), GoVersion: "go1.27.4", StartedAt: new(time.Now())})
		must(err)
		f.history = append(f.history, run)
		samples(run, "example.com/p", "Parse-4", []float64{float64(30 + i), float64(10 + i), float64(20 + i)}, true)
		if i == 0 {
			samples(run, "example.com/p", "Encode/json-4", []float64{5, 5, 6}, false)
			samples(run, "example.com/q", "Parse-4", []float64{7, 7, 7}, false)
		}
	}

	// A pull request of parser, measured against the last commit of main.
	pr := func(r store.Repository, base store.Run) (store.Run, store.Comparison) {
		run, err := st.CreateRun(ctx, store.CreateRunParams{RepositoryID: r.ID, CommitSHA: sha('d'), BaseSHA: &base.CommitSHA, PRNumber: new(int32(7))})
		must(err)
		run, err = st.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "done"})
		must(err)
		reg, err := st.SaveComparison(ctx, store.CreateComparisonParams{
			HeadRunID: run.ID, BaseRunID: base.ID, Package: "example.com/p", Benchmark: "Parse-4", Unit: "ns/op",
			BaseMedian: 21, HeadMedian: 30, DeltaPct: new(42.86), PValue: new(0.001), Verdict: "regression",
		}, []store.InsertFindingsParams{
			{Kind: "profile", Function: "p.Parse", Detail: "61% in strings.Split (22% before)", Score: 0.4},
			{Kind: "compiler", File: "parse.go", Line: 42, Function: "p.Parse", Detail: "Parse: key escapes to heap", Score: 0.9},
		})
		must(err)
		_, err = st.SaveComparison(ctx, store.CreateComparisonParams{
			HeadRunID: run.ID, BaseRunID: base.ID, Package: "example.com/p", Benchmark: "Parse-4", Unit: "allocs/op",
			BaseMedian: 2, HeadMedian: 2, Verdict: "~",
		}, nil)
		must(err)
		return run, reg
	}
	f.pr, f.regression = pr(f.parser, f.history[2])
	hiddenBase, err := st.RecordRun(ctx, store.RecordRunParams{RepositoryID: f.hidden.ID, CommitSHA: sha('e'), StartedAt: new(time.Now())})
	must(err)
	f.hiddenPR, f.hiddenCmp = pr(f.hidden, hiddenBase)
	return f
}

// call sends a request with the session token (none if empty).
func (f *fixture) call(token, method, target, contentType, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), method, target, strings.NewReader(body))
	if token != "" {
		r.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

// ok decodes a successful response after checking its status and schema.
func ok[T any](t *testing.T, w *httptest.ResponseRecorder, status int, schema string) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body)
	}
	checkSchema(t, w.Body.Bytes(), schema)
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatalf("%v: %s", err, w.Body)
	}
	return v
}

func TestSession(t *testing.T) {
	f := newFixture(t)
	u := ok[User](t, f.call(f.alice, "GET", "/api/me", "", ""), http.StatusOK, "User")
	if u.Login != "alice" || u.Name != "Alice" || u.AvatarURL != "https://avatars.example/1" {
		t.Errorf("me = %+v", u)
	}
	errorOf(t, f.call(f.expired, "GET", "/api/me", "", ""), http.StatusUnauthorized, CodeUnauthorized)
	errorOf(t, f.call("forged", "GET", "/api/me", "", ""), http.StatusUnauthorized, CodeUnauthorized)

	w := f.call(f.alice, "POST", "/api/logout", "", "")
	if w.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", w.Code, w.Body)
	}
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != SessionCookie || c[0].MaxAge >= 0 || !c[0].HttpOnly {
		t.Errorf("logout cookie: %+v", c)
	}
	errorOf(t, f.call(f.alice, "GET", "/api/me", "", ""), http.StatusUnauthorized, CodeUnauthorized)
	if w := f.call(f.bob, "GET", "/api/me", "", ""); w.Code != http.StatusOK {
		t.Errorf("bob signed out too: %d", w.Code)
	}
}

func TestStartSession(t *testing.T) {
	f := newFixture(t)
	u, err := f.st.UpsertUser(t.Context(), store.UpsertUserParams{GitHubID: 3, Login: "carol"})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if err := f.srv.StartSession(t.Context(), w, u.ID); err != nil {
		t.Fatal(err)
	}
	c := w.Result().Cookies()
	if len(c) != 1 || !c[0].HttpOnly || c[0].SameSite != http.SameSiteLaxMode || c[0].Path != "/" ||
		time.Until(c[0].Expires) < 23*time.Hour || len(c[0].Value) != 52 {
		t.Fatalf("cookie %+v", c)
	}
	me := ok[User](t, f.call(c[0].Value, "GET", "/api/me", "", ""), http.StatusOK, "User")
	if me.Login != "carol" {
		t.Errorf("me = %+v", me)
	}
	// The database only knows the hash of the token.
	var n int
	if err := f.st.Pool().QueryRow(t.Context(), `SELECT count(*) FROM sessions WHERE token_hash = $1`, []byte(c[0].Value)).Scan(&n); err != nil || n != 0 {
		t.Errorf("token stored in clear: %d %v", n, err)
	}
	if n, err := f.st.DeleteExpiredSessions(t.Context()); err != nil || n != 1 {
		t.Errorf("DeleteExpiredSessions = %d, %v; want the expired session only", n, err)
	}
}

func TestRepos(t *testing.T) {
	f := newFixture(t)
	page := ok[Page[Repo]](t, f.call(f.alice, "GET", "/api/repos?limit=2", "", ""), http.StatusOK, "RepoPage")
	if len(page.Items) != 2 || page.Items[0].FullName != "Acme/alpha" || page.Items[1].FullName != "acme/encoder" || page.NextCursor == nil {
		t.Fatalf("first page: %+v", page)
	}
	if p := page.Items[0]; p.Permission != PermissionWrite || p.Settings != (Settings{Threshold: 5, Alpha: 0.05, Count: 10, Packages: "./..."}) {
		t.Errorf("alpha: %+v", p)
	}
	page = ok[Page[Repo]](t, f.call(f.alice, "GET", "/api/repos?limit=2&cursor="+*page.NextCursor, "", ""), http.StatusOK, "RepoPage")
	if len(page.Items) != 1 || page.Items[0].FullName != "acme/Parser" || page.Items[0].Permission != PermissionAdmin || page.NextCursor != nil {
		t.Fatalf("second page: %+v", page)
	}
	bob := ok[Page[Repo]](t, f.call(f.bob, "GET", "/api/repos", "", ""), http.StatusOK, "RepoPage")
	if len(bob.Items) != 1 || bob.Items[0].ID != f.parser.ID || bob.Items[0].Permission != PermissionRead {
		t.Errorf("bob: %+v", bob)
	}

	r := ok[Repo](t, f.call(f.alice, "GET", fmt.Sprintf("/api/repos/%d", f.parser.ID), "", ""), http.StatusOK, "Repo")
	if r.Name != "Parser" || r.DefaultBranch != "main" {
		t.Errorf("repo: %+v", r)
	}
	for _, target := range []string{fmt.Sprintf("/api/repos/%d", f.hidden.ID), "/api/repos/999999", "/api/repos/abc", "/api/repos/-1"} {
		errorOf(t, f.call(f.alice, "GET", target, "", ""), http.StatusNotFound, CodeNotFound)
	}
	errorOf(t, f.call(f.alice, "GET", "/api/repos?limit=500", "", ""), http.StatusBadRequest, CodeBadRequest)
	errorOf(t, f.call(f.alice, "GET", "/api/repos?cursor=nope", "", ""), http.StatusBadRequest, CodeBadRequest)
}

func TestSettings(t *testing.T) {
	f := newFixture(t)
	target := fmt.Sprintf("/api/repos/%d/settings", f.parser.ID)
	patch := func(token, contentType, body string) *httptest.ResponseRecorder {
		return f.call(token, "PATCH", target, contentType, body)
	}
	r := ok[Repo](t, patch(f.alice, "application/merge-patch+json", `{"threshold": 3, "bench": "^Parse"}`), http.StatusOK, "Repo")
	if r.Settings != (Settings{Threshold: 3, Alpha: 0.05, Count: 10, Bench: "^Parse", Packages: "./..."}) {
		t.Errorf("after the first patch: %+v", r.Settings)
	}
	r = ok[Repo](t, patch(f.alice, "application/json", `{"threshold": null, "count": 20}`), http.StatusOK, "Repo")
	if r.Settings != (Settings{Threshold: 5, Alpha: 0.05, Count: 20, Bench: "^Parse", Packages: "./..."}) {
		t.Errorf("after the second patch: %+v", r.Settings)
	}

	e := errorOf(t, patch(f.alice, "application/json", `{"count": 3, "alpha": 0.9, "packages": "-toolexec=sh"}`), http.StatusUnprocessableEntity, CodeInvalid)
	fields := map[string]bool{}
	for _, d := range e.Details {
		fields[d.Field] = true
	}
	if len(e.Details) != 3 || !fields["count"] || !fields["alpha"] || !fields["packages"] {
		t.Errorf("details %+v", e.Details)
	}
	e = errorOf(t, patch(f.alice, "application/json", `{"threshold": "high", "color": "red"}`), http.StatusUnprocessableEntity, CodeInvalid)
	if len(e.Details) != 1 || e.Details[0].Field != "color" {
		t.Errorf("unknown field: %+v", e.Details)
	}
	e = errorOf(t, patch(f.alice, "application/json", `{"threshold": "high"}`), http.StatusUnprocessableEntity, CodeInvalid)
	if len(e.Details) != 1 || e.Details[0].Field != "threshold" || e.Details[0].Message != "must be a JSON number" {
		t.Errorf("wrong type: %+v", e.Details)
	}
	errorOf(t, patch(f.alice, "text/plain", `{}`), http.StatusUnsupportedMediaType, CodeUnsupportedMedia)
	errorOf(t, patch(f.alice, "application/json", `[]`), http.StatusBadRequest, CodeBadRequest)
	errorOf(t, patch(f.alice, "application/json", `{"bench": "`+strings.Repeat("x", 70000)+`"}`), http.StatusRequestEntityTooLarge, CodeTooLarge)
	errorOf(t, patch(f.bob, "application/json", `{"count": 30}`), http.StatusForbidden, CodeForbidden)
	errorOf(t, f.call(f.alice, "PATCH", fmt.Sprintf("/api/repos/%d/settings", f.alpha.ID), "application/json", `{}`), http.StatusForbidden, CodeForbidden)
	errorOf(t, f.call(f.alice, "PATCH", fmt.Sprintf("/api/repos/%d/settings", f.hidden.ID), "application/json", `{}`), http.StatusNotFound, CodeNotFound)

	// Nothing invalid was stored.
	got, err := f.st.GetRepository(t.Context(), f.parser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Settings != (store.Settings{Count: 20, Bench: "^Parse"}) {
		t.Errorf("stored settings %+v", got.Settings)
	}
}

func TestCreateRun(t *testing.T) {
	f := newFixture(t)
	target := fmt.Sprintf("/api/repos/%d/runs", f.alpha.ID)
	body := fmt.Sprintf(`{"commit_sha": %q, "base_sha": %q, "pr_number": 12}`, strings.ToUpper(sha('f')), sha('a'))
	w := f.call(f.alice, "POST", target, "application/json", body)
	run := ok[Run](t, w, http.StatusAccepted, "Run")
	if run.CommitSHA != sha('f') || *run.BaseSHA != sha('a') || *run.PRNumber != 12 || run.Status != "queued" || run.RepositoryID != f.alpha.ID {
		t.Errorf("run %+v", run)
	}
	if loc := w.Header().Get("Location"); loc != fmt.Sprintf("/api/runs/%d", run.ID) {
		t.Errorf("Location %q", loc)
	}
	var payload []byte
	if err := f.st.Pool().QueryRow(t.Context(), `SELECT payload FROM jobs WHERE kind = $1 AND status = 'queued'`, queue.KindMeasure).Scan(&payload); err != nil {
		t.Fatalf("no queued job: %v", err)
	}
	var p queue.MeasurePayload
	if err := json.Unmarshal(payload, &p); err != nil || p.RunID != run.ID {
		t.Errorf("job payload %s", payload)
	}
	if got := jobsOf(t, f.st, queue.KindPublish); len(got) != 1 || got[0] != fmt.Sprintf(`{"run_id": %d}`, run.ID) {
		t.Errorf("publish jobs %q", got)
	}

	e := errorOf(t, f.call(f.alice, "POST", target, "application/json", `{"commit_sha": "main", "base_sha": "abc"}`), http.StatusUnprocessableEntity, CodeInvalid)
	if len(e.Details) != 2 {
		t.Errorf("details %+v", e.Details)
	}
	e = errorOf(t, f.call(f.alice, "POST", target, "application/json", fmt.Sprintf(`{"commit_sha": %q, "base_sha": %q, "pr_number": 0}`, sha('a'), sha('a'))),
		http.StatusUnprocessableEntity, CodeInvalid)
	if len(e.Details) != 2 || e.Details[0].Field != "base_sha" || e.Details[1].Field != "pr_number" {
		t.Errorf("details %+v", e.Details)
	}
	errorOf(t, f.call(f.alice, "POST", fmt.Sprintf("/api/repos/%d/runs", f.encoder.ID), "application/json", body), http.StatusForbidden, CodeForbidden)
	errorOf(t, f.call(f.alice, "POST", fmt.Sprintf("/api/repos/%d/runs", f.hidden.ID), "application/json", body), http.StatusNotFound, CodeNotFound)
}

func TestRuns(t *testing.T) {
	f := newFixture(t)
	page := ok[Page[Run]](t, f.call(f.bob, "GET", fmt.Sprintf("/api/repos/%d/runs?limit=3", f.parser.ID), "", ""), http.StatusOK, "RunPage")
	if len(page.Items) != 3 || page.Items[0].ID != f.pr.ID || page.NextCursor == nil {
		t.Fatalf("first page: %+v", page)
	}
	page = ok[Page[Run]](t, f.call(f.bob, "GET", fmt.Sprintf("/api/repos/%d/runs?limit=3&cursor=%s", f.parser.ID, *page.NextCursor), "", ""), http.StatusOK, "RunPage")
	if len(page.Items) != 1 || page.Items[0].ID != f.history[0].ID || page.NextCursor != nil {
		t.Fatalf("second page: %+v", page)
	}

	d := ok[RunDetail](t, f.call(f.bob, "GET", fmt.Sprintf("/api/runs/%d", f.pr.ID), "", ""), http.StatusOK, "RunDetail")
	if d.ID != f.pr.ID || d.Status != "done" || *d.PRNumber != 7 || d.BaseRunID == nil || *d.BaseRunID != f.history[2].ID {
		t.Errorf("run %+v", d.Run)
	}
	if len(d.Comparisons) != 2 || d.Comparisons[0].Verdict != "regression" || d.Comparisons[0].FindingsCount != 2 ||
		d.Comparisons[1].Verdict != "~" || d.Comparisons[1].DeltaPct != nil || d.Summary["regression"] != 1 || d.Summary["~"] != 1 {
		t.Errorf("comparisons %+v, summary %v", d.Comparisons, d.Summary)
	}
	queued := ok[RunDetail](t, f.call(f.bob, "GET", fmt.Sprintf("/api/runs/%d", f.history[0].ID), "", ""), http.StatusOK, "RunDetail")
	if len(queued.Comparisons) != 0 || queued.BaseRunID != nil || len(queued.Summary) != 0 {
		t.Errorf("run without comparisons: %+v", queued)
	}

	c := ok[ComparisonDetail](t, f.call(f.bob, "GET", fmt.Sprintf("/api/comparisons/%d", f.regression.ID), "", ""), http.StatusOK, "ComparisonDetail")
	if c.Verdict != "regression" || *c.DeltaPct != 42.86 || c.FindingsCount != 2 || len(c.Findings) != 2 ||
		c.Findings[0].Kind != "compiler" || c.Findings[0].Line != 42 || c.Findings[1].Score != 0.4 {
		t.Errorf("comparison %+v", c)
	}

	for _, target := range []string{
		fmt.Sprintf("/api/runs/%d", f.hiddenPR.ID), "/api/runs/0", "/api/runs/x",
		fmt.Sprintf("/api/comparisons/%d", f.hiddenCmp.ID), "/api/comparisons/99999999",
		fmt.Sprintf("/api/repos/%d/runs", f.hidden.ID),
	} {
		errorOf(t, f.call(f.bob, "GET", target, "", ""), http.StatusNotFound, CodeNotFound)
	}
}

func TestBenchmarks(t *testing.T) {
	f := newFixture(t)
	list := ok[Page[Benchmark]](t, f.call(f.bob, "GET", fmt.Sprintf("/api/repos/%d/benchmarks", f.parser.ID), "", ""), http.StatusOK, "BenchmarkPage")
	if len(list.Items) != 3 || list.NextCursor != nil {
		t.Fatalf("benchmarks %+v", list)
	}
	enc, parse, q := list.Items[0], list.Items[1], list.Items[2]
	if enc.Name != "Encode/json-4" || enc.NsPerOp != 5 || enc.BytesPerOp != nil || enc.AllocsPerOp != nil || enc.RunID != f.history[0].ID {
		t.Errorf("Encode: %+v", enc)
	}
	// The latest run of Parse is the third one: 32, 12, 22 ns/op.
	if parse.Package != "example.com/p" || parse.Name != "Parse-4" || parse.RunID != f.history[2].ID || parse.Samples != 3 ||
		parse.NsPerOp != 22 || *parse.BytesPerOp != 32 || *parse.AllocsPerOp != 2 || parse.CommitSHA != sha('c') {
		t.Errorf("Parse: %+v", parse)
	}
	if q.Package != "example.com/q" || q.NsPerOp != 7 {
		t.Errorf("q.Parse: %+v", q)
	}

	base := fmt.Sprintf("/api/repos/%d/benchmarks/", f.parser.ID)
	e := errorOf(t, f.call(f.bob, "GET", base+"Parse-4/history", "", ""), http.StatusBadRequest, CodeBadRequest)
	if !strings.Contains(e.Message, "example.com/p, example.com/q") {
		t.Errorf("ambiguity: %q", e.Message)
	}
	h := ok[History](t, f.call(f.bob, "GET", base+"Parse-4/history?package=example.com/p&limit=2", "", ""), http.StatusOK, "History")
	if h.Package != "example.com/p" || h.Name != "Parse-4" || len(h.Items) != 2 || h.NextCursor == nil ||
		h.Items[0].RunID != f.history[2].ID || h.Items[1].RunID != f.history[1].ID || h.Items[1].NsPerOp != 21 {
		t.Fatalf("history: %+v", h)
	}
	h = ok[History](t, f.call(f.bob, "GET", base+"Parse-4/history?package=example.com/p&limit=2&cursor="+*h.NextCursor, "", ""), http.StatusOK, "History")
	if len(h.Items) != 1 || h.Items[0].RunID != f.history[0].ID || h.NextCursor != nil {
		t.Fatalf("history, page 2: %+v", h)
	}
	h = ok[History](t, f.call(f.bob, "GET", base+"Encode%2Fjson-4/history", "", ""), http.StatusOK, "History")
	if h.Name != "Encode/json-4" || h.Package != "example.com/p" || len(h.Items) != 1 {
		t.Errorf("a name with a slash: %+v", h)
	}
	errorOf(t, f.call(f.bob, "GET", base+"Nope-4/history", "", ""), http.StatusNotFound, CodeNotFound)
	errorOf(t, f.call(f.bob, "GET", base+"Parse-4/history?package=example.com/z", "", ""), http.StatusNotFound, CodeNotFound)
	errorOf(t, f.call(f.bob, "GET", base+"Parse-4/history?package=example.com/p&limit=501", "", ""), http.StatusBadRequest, CodeBadRequest)
	errorOf(t, f.call(f.alice, "GET", fmt.Sprintf("/api/repos/%d/benchmarks", f.hidden.ID), "", ""), http.StatusNotFound, CodeNotFound)
}

func TestReadyz(t *testing.T) {
	f := newFixture(t)
	w := f.call("", "GET", "/readyz", "", "")
	if w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"database":"ok","status":"ok"}` {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	f.st.Close()
	w = f.call("", "GET", "/readyz", "", "")
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("closed database: %d %s", w.Code, w.Body)
	}
	checkSchema(t, w.Body.Bytes(), "Health")
}

// TestDatabaseDown checks that a database that cannot be reached gives 503,
// not 500, and that readyz says so.
func TestDatabaseDown(t *testing.T) {
	dbURL := storetest.URL(t)
	st, err := store.Open(t.Context(), dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, err := st.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	log, _ := testLogger()
	h := New(st, testConfig(), log).Handler()

	admin, err := pgx.Connect(t.Context(), os.Getenv(storetest.EnvURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(context.Background()) }()
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	if _, err := admin.Exec(t.Context(), "DROP DATABASE "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
		t.Fatal(err)
	}
	if w := do(t, h, "GET", "/readyz", nil); w.Code != http.StatusServiceUnavailable {
		t.Errorf("readyz: %d %s", w.Code, w.Body)
	}
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/me", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: "any"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	errorOf(t, w, http.StatusServiceUnavailable, CodeUnavailable)
}

func TestRequestTimeout(t *testing.T) {
	f := newFixture(t)
	cfg := testConfig()
	cfg.RequestTimeout = time.Nanosecond
	log, logs := testLogger()
	h := New(f.st, cfg, log).Handler()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/api/repos", nil)
	r.AddCookie(&http.Cookie{Name: SessionCookie, Value: f.alice})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	errorOf(t, w, http.StatusServiceUnavailable, CodeUnavailable)
	if !strings.Contains(logs.String(), "request failed") {
		t.Errorf("timeout not logged:\n%s", logs)
	}
}

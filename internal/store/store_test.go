package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// testDatabaseURL is the variable that enables the database tests. It
// points at a PostgreSQL server where the user can create databases, like
// postgres://benchwatch:benchwatch@localhost:5432/benchwatch.
const testDatabaseURL = "BENCHWATCH_TEST_DATABASE_URL"

// emptyStore opens a new, empty database, dropped at the end of the test.
// The test is skipped with -short or when BENCHWATCH_TEST_DATABASE_URL is
// not set.
func emptyStore(t *testing.T) *Store {
	t.Helper()
	if testing.Short() {
		t.Skip("database test skipped with -short")
	}
	admin := os.Getenv(testDatabaseURL)
	if admin == "" {
		t.Skip("database test skipped: " + testDatabaseURL + " is not set")
	}
	conn, err := pgx.Connect(t.Context(), admin)
	if err != nil {
		t.Fatal(err)
	}
	name := "bwtest_" + rand.Text()[:12]
	ident := pgx.Identifier{name}.Sanitize()
	if _, err := conn.Exec(t.Context(), "CREATE DATABASE "+ident); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// t.Context() is already cancelled when cleanups run.
		ctx := context.Background()
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+ident+" WITH (FORCE)"); err != nil {
			t.Error(err)
		}
		if err := conn.Close(ctx); err != nil {
			t.Error(err)
		}
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("%s must be a URL: %v", testDatabaseURL, err)
	}
	u.Path = "/" + name
	s, err := Open(t.Context(), u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

// testStore opens a new database with every migration applied.
func testStore(t *testing.T) *Store {
	t.Helper()
	s := emptyStore(t)
	if _, err := s.Migrate(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

// sha returns a fake commit hash made of c.
func sha(c byte) string {
	b := make([]byte, 40)
	for i := range b {
		b[i] = c
	}
	return string(b)
}

// pgCode returns the SQLSTATE code of a PostgreSQL error, or "".
func pgCode(err error) string {
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok {
		return pgErr.Code
	}
	return ""
}

func newRepo(t *testing.T, s *Store, githubID int64) Repository {
	t.Helper()
	repo, err := s.UpsertRepository(t.Context(), UpsertRepositoryParams{
		GitHubID: githubID, Owner: "malo-42", Name: fmt.Sprintf("repo%d", githubID),
		InstallationID: 7, DefaultBranch: "main",
	})
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestOpenUnavailable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := Open(ctx, "postgres://nobody:secret@127.0.0.1:1/none?connect_timeout=2")
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("err = %v, want ErrUnavailable", err)
	}
	if _, err := Open(ctx, "postgres://%zz"); err == nil || errors.Is(err, ErrUnavailable) {
		t.Errorf("bad URL: err = %v, want a URL error", err)
	}
}

func TestRepositories(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	repo := newRepo(t, s, 42)
	if repo.Settings != (Settings{}) || repo.DefaultBranch != "main" {
		t.Errorf("new repository = %+v", repo)
	}
	settings := Settings{Threshold: 3, Bench: "^Parse"}
	if _, err := s.UpdateRepositorySettings(ctx, UpdateRepositorySettingsParams{ID: repo.ID, Settings: settings}); err != nil {
		t.Fatal(err)
	}

	// Renamed on GitHub: same row, new name, settings kept.
	renamed, err := s.UpsertRepository(ctx, UpsertRepositoryParams{
		GitHubID: 42, Owner: "Malo-42", Name: "BenchWatch", InstallationID: 8, DefaultBranch: "trunk",
	})
	if err != nil {
		t.Fatal(err)
	}
	if renamed.ID != repo.ID || renamed.Name != "BenchWatch" || renamed.Settings != settings || renamed.InstallationID != 8 {
		t.Errorf("after upsert = %+v", renamed)
	}
	byName, err := s.GetRepositoryByName(ctx, GetRepositoryByNameParams{Owner: "malo-42", Name: "benchwatch"})
	if err != nil || byName.ID != repo.ID {
		t.Errorf("GetRepositoryByName ignoring case = %+v, %v", byName, err)
	}
	if _, err := s.GetRepository(ctx, repo.ID+1000); !errors.Is(err, ErrNotFound) {
		t.Errorf("GetRepository(unknown): err = %v, want ErrNotFound", err)
	}

	newRepo(t, s, 43)
	list, err := s.ListRepositories(ctx)
	if err != nil || len(list) != 2 {
		t.Errorf("ListRepositories = %d, %v", len(list), err)
	}
	n, err := s.DeleteRepositoriesOfInstallation(ctx, 7)
	if err != nil || n != 1 {
		t.Errorf("DeleteRepositoriesOfInstallation(7) = %d, %v; want 1", n, err)
	}
}

func TestRunLifecycle(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)

	base, pr := sha('b'), int32(12)
	run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('a'), BaseSHA: &base, PRNumber: &pr})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != "queued" || run.StartedAt != nil || *run.PRNumber != 12 {
		t.Errorf("new run = %+v", run)
	}
	run, err = s.StartRun(ctx, StartRunParams{ID: run.ID, GoVersion: "go1.27.4"})
	if err != nil || run.Status != "running" || run.StartedAt == nil {
		t.Fatalf("StartRun = %+v, %v", run, err)
	}
	if _, err := s.StartRun(ctx, StartRunParams{ID: run.ID}); !errors.Is(err, ErrNotFound) {
		t.Errorf("StartRun twice: err = %v, want ErrNotFound", err)
	}
	if _, err := s.FinishRun(ctx, FinishRunParams{ID: run.ID, Status: "queued"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("FinishRun with status queued: err = %v, want ErrNotFound", err)
	}
	run, err = s.FinishRun(ctx, FinishRunParams{ID: run.ID, Status: "failed", Error: "build failed"})
	if err != nil || run.Status != "failed" || run.FinishedAt == nil || run.Error != "build failed" {
		t.Errorf("FinishRun = %+v, %v", run, err)
	}
	if _, err := s.FinishRun(ctx, FinishRunParams{ID: run.ID, Status: "done"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("FinishRun of a finished run: err = %v, want ErrNotFound", err)
	}
	early, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('c')})
	if err != nil {
		t.Fatal(err)
	}
	early, err = s.FinishRun(ctx, FinishRunParams{ID: early.ID, Status: "failed", Error: "no base"})
	if err != nil || early.StartedAt == nil || early.FinishedAt == nil {
		t.Errorf("FinishRun of a queued run = %+v, %v; want failed with both dates", early, err)
	}

	for name, p := range map[string]CreateRunParams{
		"short sha":   {RepositoryID: repo.ID, CommitSHA: "abc123"},
		"upper case":  {RepositoryID: repo.ID, CommitSHA: sha('A')},
		"pr number 0": {RepositoryID: repo.ID, CommitSHA: sha('a'), PRNumber: new(int32(0))},
	} {
		if _, err := s.CreateRun(ctx, p); pgCode(err) != "23514" {
			t.Errorf("%s: err = %v, want a check violation (23514)", name, err)
		}
	}
	if _, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID + 1000, CommitSHA: sha('a')}); pgCode(err) != "23503" {
		t.Errorf("unknown repository: err = %v, want a foreign key violation (23503)", err)
	}
}

func TestListRunsCursor(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	var ids []int64
	for c := range byte(5) {
		run, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('a' + c)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, run.ID)
	}
	slices.Reverse(ids) // most recent first

	var got []int64
	p := ListRunsParams{RepositoryID: repo.ID, MaxRows: 2}
	for {
		page, err := s.ListRuns(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		for _, r := range page {
			got = append(got, r.ID)
		}
		last := page[len(page)-1]
		p.BeforeCreated, p.BeforeID = &last.CreatedAt, &last.ID
	}
	if !slices.Equal(got, ids) {
		t.Errorf("pages give %v, want %v", got, ids)
	}
}

func TestSamplesAndComparisons(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()
	repo := newRepo(t, s, 1)
	baseRun, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('b')})
	if err != nil {
		t.Fatal(err)
	}
	headRun, err := s.CreateRun(ctx, CreateRunParams{RepositoryID: repo.ID, CommitSHA: sha('c')})
	if err != nil {
		t.Fatal(err)
	}

	allocs := 3.0
	var samples []InsertSamplesParams
	for i := range int32(3) {
		samples = append(samples, InsertSamplesParams{
			RunID: headRun.ID, Package: "example.com/kv", Benchmark: "ParseKV-4",
			Iteration: 2 - i, NsPerOp: 100 + float64(i), AllocsPerOp: &allocs,
		})
	}
	n, err := s.InsertSamples(ctx, samples)
	if err != nil || n != 3 {
		t.Fatalf("InsertSamples = %d, %v", n, err)
	}
	list, err := s.ListSamples(ctx, headRun.ID)
	if err != nil || len(list) != 3 || list[0].Iteration != 0 || list[0].BytesPerOp != nil || *list[0].AllocsPerOp != 3 {
		t.Errorf("ListSamples = %+v, %v", list, err)
	}
	if _, err := s.InsertSamples(ctx, samples[:1]); pgCode(err) != "23505" {
		t.Errorf("duplicate sample: err = %v, want a unique violation (23505)", err)
	}

	delta, p := 18.0, 0.002
	c := CreateComparisonParams{
		HeadRunID: headRun.ID, BaseRunID: baseRun.ID, Package: "example.com/kv", Benchmark: "ParseKV-4",
		Unit: "ns/op", BaseMedian: 100, HeadMedian: 118, DeltaPct: &delta, PValue: &p, Verdict: "regression",
	}
	findings := []InsertFindingsParams{
		{Kind: "profile", Function: "strings.genSplit", Detail: "61% in strings.genSplit (22% before)", Score: 0.39},
		{Kind: "compiler", File: "kv.go", Line: 42, Function: "ParseKV", Detail: "key escapes to heap", Score: 0.61},
	}
	saved, err := s.SaveComparison(ctx, c, findings)
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.ListFindings(ctx, saved.ID)
	if err != nil || len(got) != 2 || got[0].Line != 42 || got[0].ComparisonID != saved.ID {
		t.Errorf("ListFindings = %+v, %v; want the compiler cause first", got, err)
	}

	// A finding that breaks a constraint rolls the comparison back too.
	c.Unit = "allocs/op"
	_, err = s.SaveComparison(ctx, c, []InsertFindingsParams{{Kind: "guess", Function: "f", Detail: "d", Score: 0.5}})
	if pgCode(err) != "23514" {
		t.Errorf("bad finding: err = %v, want a check violation", err)
	}
	cs, err := s.ListComparisons(ctx, headRun.ID)
	if err != nil || len(cs) != 1 {
		t.Errorf("ListComparisons = %d, %v; want 1 (the second one rolled back)", len(cs), err)
	}

	// Deleting the repository removes everything below it.
	if _, err := s.DeleteRepositoriesOfInstallation(ctx, repo.InstallationID); err != nil {
		t.Fatal(err)
	}
	var left int
	err = s.Pool().QueryRow(ctx, `SELECT (SELECT count(*) FROM runs) + (SELECT count(*) FROM samples)
		+ (SELECT count(*) FROM comparisons) + (SELECT count(*) FROM findings)`).Scan(&left)
	if err != nil || left != 0 {
		t.Errorf("%d rows left after deleting the repository, %v", left, err)
	}
}

func TestInTx(t *testing.T) {
	s := testStore(t)
	ctx := t.Context()

	boom := errors.New("boom")
	id, err := InTx(ctx, s, func(q *Queries) (int64, error) {
		repo, err := q.UpsertRepository(ctx, UpsertRepositoryParams{GitHubID: 9, Owner: "o", Name: "n", InstallationID: 1, DefaultBranch: "main"})
		return repo.ID, errors.Join(err, boom)
	})
	if !errors.Is(err, boom) || id != 0 {
		t.Errorf("InTx = %d, %v; want 0 and boom", id, err)
	}
	if _, err := s.GetRepositoryByGitHubID(ctx, 9); !errors.Is(err, ErrNotFound) {
		t.Errorf("after rollback: err = %v, want ErrNotFound", err)
	}

	func() {
		defer func() { _ = recover() }()
		_ = s.Tx(ctx, func(q *Queries) error {
			if _, err := q.UpsertRepository(ctx, UpsertRepositoryParams{GitHubID: 10, Owner: "o", Name: "n", InstallationID: 1, DefaultBranch: "main"}); err != nil {
				return err
			}
			panic("in the middle")
		})
	}()
	if _, err := s.GetRepositoryByGitHubID(ctx, 10); !errors.Is(err, ErrNotFound) {
		t.Errorf("after a panic: err = %v, want ErrNotFound", err)
	}
}

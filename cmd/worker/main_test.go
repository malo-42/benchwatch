package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/sandbox"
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
	code := run(t.Context(), func(string) string { return "" }, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "DATABASE_URL is required") {
		t.Errorf("run without configuration = %d, %q; want 2 and the missing variable", code, stderr.String())
	}
}

// TestDockerWorker runs the whole worker, with Docker, a real PostgreSQL
// and a local Git repository, until it has measured one run, then stops it
// like SIGTERM would.
func TestDockerWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("Docker test skipped with -short")
	}
	d, err := sandbox.New(t.Context(), sandbox.Spec{})
	if errors.Is(err, sandbox.ErrUnavailable) {
		t.Skipf("Docker test skipped: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	dbURL := storetest.URL(t)
	ctx := t.Context()
	s, err := store.Open(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	// The repository lives in the cache directory, which the containers
	// mount: git fetches it from there.
	cache, work := t.TempDir(), t.TempDir()
	src := filepath.Join(cache, "repos", "o", "m")
	// In head, the slice of Sum escapes to the heap: one allocation more,
	// and a compiler decision that explains it.
	files := map[string]string{
		"go.mod":      goMod,
		"sum.go":      strings.Replace(baseSum, "make([]int, len(xs))", "make([]int, 100)", 1),
		"sum_test.go": strings.Replace(sumTest, "KEEP", "1", 1),
	}
	base, head := gitRepoFiles(t, mkdir(t, src), files, func(files map[string]string) {
		files["sum.go"] = strings.Replace(files["sum.go"], "copy(ys, xs)", "copy(ys, xs)\n\tkeep = ys", 1) + "\nvar keep []int\n"
	})
	repo, err := s.UpsertRepository(ctx, store.UpsertRepositoryParams{GitHubID: 1, Owner: "o", Name: "m", InstallationID: 1, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateRepositorySettings(ctx, store.UpdateRepositorySettingsParams{ID: repo.ID, Settings: store.Settings{Count: 4, Bench: "Sum"}}); err != nil {
		t.Fatal(err)
	}
	r, err := s.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: head, BaseSHA: &base})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.Enqueue(ctx, s.Queries, queue.KindMeasure, queue.MeasurePayload{RunID: r.ID}); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"DATABASE_URL":              dbURL,
		"BENCHWATCH_WORK_DIR":       work,
		"BENCHWATCH_CACHE_DIR":      cache,
		"BENCHWATCH_GIT_URL":        "file://" + filepath.Join(cache, "repos") + "/{owner}/{name}",
		"BENCHWATCH_SANDBOX_CPUSET": "0",
		"BENCHWATCH_LOG_LEVEL":      "debug",
	}
	if os.Geteuid() == 0 {
		// Like the image of the worker: the containers run as another
		// user, who must be able to read the repository.
		env["BENCHWATCH_SANDBOX_USER"] = "65532:65532"
		chownAll(t, filepath.Join(cache, "repos"), 65532, 65532)
	}
	stderr := &syncBuffer{}
	workerCtx, stop := context.WithCancel(ctx)
	code := make(chan int, 1)
	go func() { code <- run(workerCtx, func(k string) string { return env[k] }, stderr) }()

	deadline := time.Now().Add(5 * time.Minute)
	for {
		got, err := s.GetRun(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Status == "done" || got.Status == "failed" {
			r = got
			break
		}
		if time.Now().After(deadline) {
			stop()
			t.Fatalf("run still %s after 5 minutes; worker log:\n%s", got.Status, stderr.String())
		}
		time.Sleep(200 * time.Millisecond)
	}
	stop()
	if c := <-code; c != 0 {
		t.Errorf("worker exit code %d after SIGTERM, want 0", c)
	}
	if r.Status != "done" {
		t.Fatalf("run %s: %s\nworker log:\n%s", r.Status, r.Error, stderr.String())
	}

	cs, err := s.ListComparisons(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	found, explained := false, false
	for _, c := range cs {
		t.Logf("%s %s: %s", c.Benchmark, c.Unit, c.Verdict)
		if c.Benchmark != "Sum" || c.Unit != "allocs/op" {
			continue
		}
		found = c.Verdict == bench.VerdictRegression
		fs, err := s.ListFindings(ctx, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range fs {
			t.Logf("  probable cause (%s, %.2f): %s", f.Kind, f.Score, f.Detail)
			explained = explained || (f.Kind == "compiler" && strings.Contains(f.Detail, "escapes to heap"))
		}
	}
	if !found {
		t.Errorf("no regression on Sum allocs/op (one CPU: the name has no -N suffix)")
	}
	if !explained {
		t.Errorf("the regression of Sum allocs/op is not explained by the escape of its slice")
	}
	for _, want := range []string{"pool started", "job done", "pool stopped"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("worker log has no %q", want)
		}
	}
}

// chownAll gives the tree of root to uid:gid.
func chownAll(t *testing.T, root string, uid, gid int) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(path, uid, gid)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func mkdir(t *testing.T, dir string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/sandbox"
	"github.com/malo-42/benchwatch/internal/sandbox/sandboxtest"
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
	code := run(t.Context(), nil, func(string) string { return "" }, io.Discard, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "DATABASE_URL is required") {
		t.Errorf("run without configuration = %d, %q; want 2 and the missing variable", code, stderr.String())
	}
}

func TestRunFlags(t *testing.T) {
	env := map[string]string{"DATABASE_URL": "postgres://db/bw", "BENCHWATCH_SANDBOX_USER": "65532:65532", "BENCHWATCH_ADMIN_ADDR": "127.0.0.1:1"}
	getenv := func(k string) string { return env[k] }
	for _, tt := range []struct {
		args           []string
		admin          string
		code           int
		stdout, stderr string
	}{
		{[]string{"-version"}, "", 0, "worker ", ""},
		{[]string{"-h"}, "", 0, "", "-healthcheck"},
		{[]string{"-nope"}, "", 2, "", "flag provided but not defined"},
		{[]string{"work"}, "", 2, "", `unexpected argument "work"`},
		{[]string{"-healthcheck"}, "127.0.0.1:1", 1, "", "worker: admin: "}, // nothing listens
		{[]string{"-healthcheck"}, "off", 2, "", "BENCHWATCH_ADMIN_ADDR=off"},
	} {
		if tt.admin != "" {
			env["BENCHWATCH_ADMIN_ADDR"] = tt.admin
		}
		var stdout, stderr bytes.Buffer
		code := run(t.Context(), tt.args, getenv, &stdout, &stderr)
		if code != tt.code || !strings.Contains(stdout.String(), tt.stdout) || !strings.Contains(stderr.String(), tt.stderr) {
			t.Errorf("worker %q = %d, stdout %q, stderr %q; want %d, %q, %q", tt.args, code, stdout.String(), stderr.String(), tt.code, tt.stdout, tt.stderr)
		}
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
	// Its start removes every container of the sandbox.
	sandboxtest.Lock(t)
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
		"BENCHWATCH_ADMIN_ADDR":     "127.0.0.1:0",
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
	go func() { code <- run(workerCtx, nil, func(k string) string { return env[k] }, io.Discard, stderr) }()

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

	// The admin server of the running worker: ready, with the metrics of
	// the job it ran.
	m := regexp.MustCompile(`msg="admin server listening" addr=(\S+)`).FindStringSubmatch(stderr.String())
	if m == nil {
		stop()
		t.Fatalf("no admin server in the log:\n%s", stderr.String())
	}
	env["BENCHWATCH_ADMIN_ADDR"] = m[1]
	var probeErr bytes.Buffer
	if c := run(ctx, []string{"-healthcheck"}, func(k string) string { return env[k] }, io.Discard, &probeErr); c != 0 {
		t.Errorf("worker -healthcheck = %d: %s", c, probeErr.String())
	}
	// The run is done before the pool settles its job: wait for it.
	wants := []string{
		`benchwatch_jobs_total{kind="measure",outcome="done"} 1`,
		`benchwatch_queue_jobs{kind="measure",state="ready"} 0`,
		`benchwatch_job_duration_seconds_count{kind="measure"} 1`,
		"go_goroutines ",
	}
	var missing []string
	var metrics string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		metrics = httpGet(t, "http://"+m[1]+"/metrics")
		missing = slices.DeleteFunc(slices.Clone(wants), func(want string) bool { return strings.Contains(metrics, want) })
		if len(missing) == 0 {
			break
		}
	}
	for _, want := range missing {
		t.Errorf("no %q in the metrics of the worker", want)
	}
	if len(missing) > 0 {
		for line := range strings.Lines(metrics) {
			if strings.HasPrefix(line, "benchwatch_jobs") {
				t.Log(strings.TrimSpace(line))
			}
		}
		t.Logf("worker log:\n%s", stderr.String())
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

// httpGet returns the body of url, which must answer 200.
func httpGet(t *testing.T, url string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s, %v", url, resp.Status, err)
	}
	return string(body)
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

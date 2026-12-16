package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/sandbox"
	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/internal/store/storetest"
)

// localSandbox runs the commands on this machine, with the environment of
// its Spec. The cache variables are left out so that the tests share the
// caches of the machine, and GOTOOLCHAIN so that its go may switch
// versions.
type localSandbox struct{ env []string }

func (l localSandbox) Exec(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	return bench.Exec(ctx, dir, append(append([]string{}, l.env...), env...), name, args...)
}

func (localSandbox) Close() error { return nil }

func newLocalSandbox(_ context.Context, spec sandbox.Spec) (Sandbox, error) {
	var env []string
	for _, kv := range spec.Env {
		if k, _, _ := strings.Cut(kv, "="); k != "GOMODCACHE" && k != "GOCACHE" && k != "GOTOOLCHAIN" {
			env = append(env, kv)
		}
	}
	return localSandbox{env: env}, nil
}

// fakeAnalyzer finds one cause for each regression.
type fakeAnalyzer struct{}

func (fakeAnalyzer) Regressions(_ context.Context, _ explain.Sources, rows []bench.Row, _ func(string, ...any)) ([]explain.Explanation, error) {
	var why []explain.Explanation
	for _, r := range rows {
		if r.Verdict == bench.VerdictRegression {
			why = append(why, explain.Explanation{Package: r.Package, Name: r.Name, Unit: r.Unit, Findings: []explain.Finding{
				{Kind: explain.FindingCompiler, File: "sum.go", Line: 4, Func: "Sum", Detail: "Sum: make([]int, len(xs)) escapes to heap", Score: 0.9},
			}})
		}
	}
	return why, nil
}

// The measured module: Sum allocates once in base and twice in head, and
// BenchmarkKeep changes between the versions.
const (
	goMod   = "module example.com/m\n\ngo 1.27.0\n"
	baseSum = `package m

func Sum(xs []int) int {
	ys := make([]int, len(xs))
	copy(ys, xs)
	t := 0
	for _, y := range ys {
		t += y
	}
	return t
}
`
	sumTest = `package m

import "testing"

var sink int

func BenchmarkSum(b *testing.B) {
	xs := make([]int, 100)
	for b.Loop() {
		sink = Sum(xs)
	}
}

func BenchmarkKeep(b *testing.B) {
	for b.Loop() {
		sink += KEEP
	}
}
`
)

// gitRepo creates a repository in dir with a base and a head commit and
// returns their hashes. edit changes the files of head.
func gitRepo(t *testing.T, dir string, edit func(files map[string]string)) (base, head string) {
	t.Helper()
	files := map[string]string{"go.mod": goMod, "sum.go": baseSum, "sum_test.go": strings.Replace(sumTest, "KEEP", "1", 1)}
	return gitRepoFiles(t, dir, files, edit)
}

// gitRepoFiles is gitRepo with the files of base.
func gitRepoFiles(t *testing.T, dir string, files map[string]string, edit func(files map[string]string)) (base, head string) {
	t.Helper()
	write := func() {
		for name, content := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	write()
	git("add", ".")
	git("commit", "--quiet", "-m", "base")
	base = git("rev-parse", "HEAD")
	edit(files)
	write()
	git("commit", "--quiet", "-am", "head")
	return base, git("rev-parse", "HEAD")
}

// slowerHead makes Sum allocate twice and changes BenchmarkKeep.
func slowerHead(files map[string]string) {
	files["sum.go"] = strings.Replace(baseSum, "copy(ys, xs)", "copy(ys, xs)\n\tys = append(ys[:len(ys):len(ys)], 0)", 1)
	files["sum_test.go"] = strings.Replace(sumTest, "KEEP", "2", 1)
}

type fixture struct {
	s          *store.Store
	m          *Measurer
	run        store.Run
	job        store.Job
	src        string // the measured repository
	base, head string // its two commits
}

// newFixture stores a repository and a run of head against base, and
// queues its job.
func newFixture(t *testing.T, edit func(map[string]string)) *fixture {
	t.Helper()
	s := storetest.New(t)
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	src := t.TempDir()
	base, head := gitRepo(t, src, edit)
	ctx := t.Context()
	repo, err := s.UpsertRepository(ctx, store.UpsertRepositoryParams{GitHubID: 1, Owner: "o", Name: "m", InstallationID: 1, DefaultBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.UpdateRepositorySettings(ctx, store.UpdateRepositorySettingsParams{ID: repo.ID, Settings: store.Settings{Count: 4, Bench: "Sum|Keep"}}); err != nil {
		t.Fatal(err)
	}
	run, err := s.CreateRun(ctx, store.CreateRunParams{RepositoryID: repo.ID, CommitSHA: head, BaseSHA: &base})
	if err != nil {
		t.Fatal(err)
	}
	job, err := queue.Enqueue(ctx, s.Queries, queue.KindMeasure, queue.MeasurePayload{RunID: run.ID})
	if err != nil {
		t.Fatal(err)
	}
	job.Attempts = 1 // as claimed
	m := &Measurer{
		Store:       s,
		NewSandbox:  newLocalSandbox,
		NewRunner:   func(exec bench.ExecFunc) Runner { return bench.Runner{Exec: exec} },
		NewAnalyzer: func(bench.ExecFunc) Analyzer { return fakeAnalyzer{} },
		CloneURL:    func(store.Repository) string { return "file://" + src },
		WorkDir:     t.TempDir(),
		CacheDir:    t.TempDir(),
		Image:       sandbox.DefaultImage,
		Timeout:     5 * time.Minute,
		Logger:      slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return &fixture{s: s, m: m, run: run, job: job, src: src, base: base, head: head}
}

func (f *fixture) reload(t *testing.T) store.Run {
	t.Helper()
	run, err := f.s.GetRun(context.Background(), f.run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func TestMeasure(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx := t.Context()
	if err := f.m.Handle(ctx, f.job); err != nil {
		t.Fatal(err)
	}

	run := f.reload(t)
	if run.Status != "done" || run.StartedAt == nil || run.FinishedAt == nil || !strings.HasPrefix(run.GoVersion, "go1.") {
		t.Errorf("run = %+v", run)
	}
	cs, err := f.s.ListComparisons(ctx, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	verdicts := make(map[string]string)
	for _, c := range cs {
		verdicts[bench.BenchFunc(c.Benchmark)+" "+c.Unit] = c.Verdict
	}
	if verdicts["Sum allocs/op"] != bench.VerdictRegression {
		t.Errorf("Sum allocs/op: %q, want regression (1 then 2 allocations)", verdicts["Sum allocs/op"])
	}
	for _, unit := range []string{"ns/op", "B/op", "allocs/op"} {
		if v := verdicts["Keep "+unit]; v != bench.VerdictModified {
			t.Errorf("Keep %s: %q, want modified", unit, v)
		}
	}

	baseRunID := cs[0].BaseRunID
	baseRun, err := f.s.GetRun(ctx, baseRunID)
	if err != nil || baseRun.Status != "done" || baseRun.CommitSHA != *run.BaseSHA {
		t.Errorf("base run = %+v, %v", baseRun, err)
	}
	// Both runs know the date of their commit, for the history.
	head, err := f.s.GetRun(ctx, run.ID)
	if err != nil || head.CommittedAt == nil || baseRun.CommittedAt == nil ||
		head.CommittedAt.Before(*baseRun.CommittedAt) || time.Since(*head.CommittedAt) > time.Hour {
		t.Errorf("commit dates: head %v, base %v, %v", head.CommittedAt, baseRun.CommittedAt, err)
	}
	for _, id := range []int64{run.ID, baseRunID} {
		samples, err := f.s.ListSamples(ctx, id)
		if err != nil || len(samples) != 8 || samples[3].Iteration != 3 || samples[0].AllocsPerOp == nil {
			t.Errorf("run %d: %d samples, %v; want 4 per benchmark", id, len(samples), err)
		}
	}
	for _, c := range cs {
		if bench.BenchFunc(c.Benchmark) != "Sum" || c.Unit != "allocs/op" {
			continue
		}
		found, err := f.s.ListFindings(ctx, c.ID)
		if err != nil || len(found) != 1 || found[0].Line != 4 {
			t.Errorf("findings of Sum allocs/op = %+v, %v", found, err)
		}
		if c.DeltaPct == nil || *c.DeltaPct != 100 {
			t.Errorf("delta of Sum allocs/op = %v, want +100%%", c.DeltaPct)
		}
	}
	if entries, _ := os.ReadDir(f.m.WorkDir); len(entries) != 0 {
		t.Errorf("job directory left behind: %v", entries)
	}

	// The job ran again (a retry after the run was saved): nothing to do.
	if err := f.m.Handle(ctx, f.job); err != nil {
		t.Errorf("Handle of a done run = %v, want nil", err)
	}
}

func TestMeasureBrokenHead(t *testing.T) {
	f := newFixture(t, func(files map[string]string) {
		files["sum.go"] = strings.Replace(baseSum, "return t", "return u", 1)
	})
	err := f.m.Handle(t.Context(), f.job)
	if !errors.Is(err, queue.ErrPermanent) {
		t.Fatalf("err = %v, want a permanent failure", err)
	}
	run := f.reload(t)
	if run.Status != "failed" || !strings.Contains(run.Error, "undefined: u") {
		t.Errorf("run = %+v, want failed with the compiler error", run)
	}
}

func TestMeasureRetries(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx := t.Context()
	f.m.NewSandbox = func(context.Context, sandbox.Spec) (Sandbox, error) {
		return nil, errors.New("docker is down")
	}

	f.job.Attempts, f.job.MaxAttempts = 1, 2
	err := f.m.Handle(ctx, f.job)
	if err == nil || errors.Is(err, queue.ErrPermanent) {
		t.Fatalf("first attempt: err = %v, want a temporary failure", err)
	}
	if run := f.reload(t); run.Status != "queued" {
		t.Errorf("after a temporary failure, run = %+v, want queued", run)
	}

	// A worker died in the middle of the run: the next attempt starts over.
	if _, err := f.s.StartRun(ctx, store.StartRunParams{ID: f.run.ID}); err != nil {
		t.Fatal(err)
	}
	f.job.Attempts = 2
	if err := f.m.Handle(ctx, f.job); err == nil {
		t.Fatal("last attempt: err = nil")
	}
	if run := f.reload(t); run.Status != "failed" || run.Error != "docker is down" {
		t.Errorf("after the last attempt, run = %+v, want failed", run)
	}
}

func TestMeasureBadJobs(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx := t.Context()
	for name, payload := range map[string]string{"not JSON": `[`, "unknown run": `{"run_id": 999999}`} {
		job := f.job
		job.Payload = []byte(payload)
		if err := f.m.Handle(ctx, job); !errors.Is(err, queue.ErrPermanent) {
			t.Errorf("%s: err = %v, want a permanent failure", name, err)
		}
	}
	noBase, err := f.s.CreateRun(ctx, store.CreateRunParams{RepositoryID: f.run.RepositoryID, CommitSHA: f.run.CommitSHA})
	if err != nil {
		t.Fatal(err)
	}
	job := f.job
	job.Payload = []byte(`{"run_id": ` + strconv.FormatInt(noBase.ID, 10) + `}`)
	if err := f.m.Handle(ctx, job); !errors.Is(err, queue.ErrPermanent) {
		t.Errorf("run without base: err = %v, want a permanent failure", err)
	}
}

// commitOn commits a new file on top of parent in the repository dir, and
// returns the new commit.
func commitOn(t *testing.T, dir, parent, file string) string {
	t.Helper()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("checkout", "--quiet", "--detach", parent)
	if err := os.WriteFile(filepath.Join(dir, file), []byte(file+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", file)
	git("commit", "--quiet", "-m", "add "+file)
	return git("rev-parse", "HEAD")
}

// publications returns the number of publish jobs queued for the run.
func publications(t *testing.T, s *store.Store, runID int64) int {
	t.Helper()
	var n int
	err := s.Pool().QueryRow(t.Context(),
		`SELECT count(*) FROM jobs WHERE kind = 'publish' AND (payload->>'run_id')::bigint = $1`, runID).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMeasurePublishes(t *testing.T) {
	f := newFixture(t, slowerHead)
	if err := f.m.Handle(t.Context(), f.job); err != nil {
		t.Fatal(err)
	}
	if n := publications(t, f.s, f.run.ID); n != 2 {
		t.Errorf("%d publications, want 2: when the run starts and when it is done", n)
	}
}

// TestMeasureProgress follows the events of a run while it is measured:
// the phases that the worker sends, and the changes of status that the
// database announces.
func TestMeasureProgress(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx, cancel := context.WithCancel(t.Context())
	var (
		mu     sync.Mutex
		events []string
	)
	ready, listened := make(chan struct{}), make(chan error, 1)
	go func() {
		listened <- f.s.Listen(ctx, store.RunEventsChannel, func() { close(ready) }, func(payload string) {
			ev, err := store.ParseRunEvent(payload)
			if err != nil || ev.RepositoryID != f.run.RepositoryID {
				t.Errorf("event %s: %v", payload, err)
			}
			if ev.RunID != f.run.ID {
				return // the run of the base commit, recorded when the head is done
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case ev.Status != "":
				events = append(events, "status "+ev.Status)
			case ev.Phase == store.PhaseMeasuring:
				events = append(events, fmt.Sprintf("measuring %d/%d", ev.Round, ev.Rounds))
			default:
				events = append(events, ev.Phase)
			}
		})
	}()
	<-ready
	if err := f.m.Handle(ctx, f.job); err != nil {
		t.Fatal(err)
	}
	// The last notification is sent when the run is done.
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(events)
		last := ""
		if n > 0 {
			last = events[n-1]
		}
		mu.Unlock()
		if last == "status done" || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-listened; !errors.Is(err, context.Canceled) {
		t.Errorf("Listen: %v", err)
	}
	want := []string{"fetching", "status running", "compiling", "measuring 1/4", "measuring 2/4", "measuring 3/4", "measuring 4/4", "explaining", "status done"}
	if !slices.Equal(events, want) {
		t.Errorf("events:\n%s\nwant:\n%s", strings.Join(events, "\n"), strings.Join(want, "\n"))
	}
}

func TestMeasureMergeBase(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx := t.Context()
	// The base branch moved on after head was branched off base.
	moved := commitOn(t, f.src, f.base, "NEWS.md")
	run, err := f.s.CreateRun(ctx, store.CreateRunParams{RepositoryID: f.run.RepositoryID, CommitSHA: f.head, BaseSHA: &moved, PRNumber: new(int32(3))})
	if err != nil {
		t.Fatal(err)
	}
	job := f.job
	job.Payload = []byte(`{"run_id": ` + strconv.FormatInt(run.ID, 10) + `, "merge_base": true}`)
	if err := f.m.Handle(ctx, job); err != nil {
		t.Fatal(err)
	}
	run, err = f.s.GetRun(ctx, run.ID)
	if err != nil || run.Status != "done" || *run.BaseSHA != f.base {
		t.Fatalf("run = %+v, %v; want done against the merge base %s", run, err, f.base)
	}
	cs, err := f.s.ListComparisons(ctx, run.ID)
	if err != nil || len(cs) == 0 {
		t.Fatalf("comparisons: %d, %v", len(cs), err)
	}
	if baseRun, err := f.s.GetRun(ctx, cs[0].BaseRunID); err != nil || baseRun.CommitSHA != f.base {
		t.Errorf("base run = %+v, %v; want the merge base", baseRun, err)
	}

	// A head already in the base: the merge base is the head itself.
	ahead := commitOn(t, f.src, f.head, "MORE.md")
	run, err = f.s.CreateRun(ctx, store.CreateRunParams{RepositoryID: f.run.RepositoryID, CommitSHA: f.head, BaseSHA: &ahead})
	if err != nil {
		t.Fatal(err)
	}
	job.Payload = []byte(`{"run_id": ` + strconv.FormatInt(run.ID, 10) + `, "merge_base": true}`)
	if err := f.m.Handle(ctx, job); !errors.Is(err, queue.ErrPermanent) {
		t.Fatalf("head in the base: err = %v, want a permanent failure", err)
	}
	if run, _ = f.s.GetRun(ctx, run.ID); run.Status != "failed" || !strings.Contains(run.Error, "nothing to compare") {
		t.Errorf("run = %+v", run)
	}
}

// recordingSandbox notes, for each command, whether it got the variable
// BW_TEST_GIT.
type recordingSandbox struct {
	Sandbox
	notes *[]string
}

func (r recordingSandbox) Exec(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := name
	if len(args) > 2 && args[0] == "-C" {
		cmd += " " + args[2]
	} else if len(args) > 0 {
		cmd += " " + args[0]
	}
	*r.notes = append(*r.notes, fmt.Sprintf("%s %v", cmd, slices.Contains(env, "BW_TEST_GIT=1")))
	return r.Sandbox.Exec(ctx, dir, env, name, args...)
}

func TestMeasureGitEnv(t *testing.T) {
	f := newFixture(t, slowerHead)
	var notes []string
	f.m.NewSandbox = func(ctx context.Context, spec sandbox.Spec) (Sandbox, error) {
		sb, err := newLocalSandbox(ctx, spec)
		return recordingSandbox{Sandbox: sb, notes: &notes}, err
	}
	var asked store.Repository
	f.m.GitEnv = func(_ context.Context, repo store.Repository) ([]string, error) {
		asked = repo
		return []string{"BW_TEST_GIT=1"}, nil
	}
	if err := f.m.Handle(t.Context(), f.job); err != nil {
		t.Fatal(err)
	}
	if asked.ID != f.run.RepositoryID {
		t.Errorf("GitEnv asked for %+v", asked)
	}
	for _, n := range notes {
		withEnv := strings.HasSuffix(n, " true")
		wantEnv := strings.HasPrefix(n, "git ") && !strings.HasPrefix(n, "git init")
		if withEnv != wantEnv {
			t.Errorf("%s: credentials given %v, want %v", n, withEnv, wantEnv)
		}
	}
	if !slices.Contains(notes, "git fetch true") || !slices.Contains(notes, "git worktree true") {
		t.Errorf("commands = %v", notes)
	}

	f.m.GitEnv = func(context.Context, store.Repository) ([]string, error) {
		return nil, queue.Permanent(errors.New("no token"))
	}
	run, err := f.s.CreateRun(t.Context(), store.CreateRunParams{RepositoryID: f.run.RepositoryID, CommitSHA: f.head, BaseSHA: &f.base})
	if err != nil {
		t.Fatal(err)
	}
	job := f.job
	job.Payload = []byte(`{"run_id": ` + strconv.FormatInt(run.ID, 10) + `}`)
	if err := f.m.Handle(t.Context(), job); !errors.Is(err, queue.ErrPermanent) || !strings.Contains(err.Error(), "credentials of o/m") {
		t.Errorf("err = %v, want a permanent failure about the credentials", err)
	}
}

func TestMeasureCancelledRun(t *testing.T) {
	f := newFixture(t, slowerHead)
	ctx := t.Context()
	pr := int32(9)
	run, err := f.s.CreateRun(ctx, store.CreateRunParams{RepositoryID: f.run.RepositoryID, CommitSHA: f.head, BaseSHA: &f.base, PRNumber: &pr})
	if err != nil {
		t.Fatal(err)
	}
	job := f.job
	job.Payload = []byte(`{"run_id": ` + strconv.FormatInt(run.ID, 10) + `}`)
	// A newer commit cancels the run while the worker fetches it.
	f.m.GitEnv = func(context.Context, store.Repository) ([]string, error) {
		_, err := f.s.CancelRuns(ctx, store.CancelRunsParams{RepositoryID: run.RepositoryID, PRNumber: &pr, Reason: "superseded"})
		return nil, err
	}
	if err := f.m.Handle(ctx, job); err != nil {
		t.Fatalf("err = %v, want nil: the run was cancelled", err)
	}
	if run, _ = f.s.GetRun(ctx, run.ID); run.Status != "cancelled" {
		t.Errorf("run = %+v, want cancelled", run)
	}
	if err := f.m.Handle(ctx, job); err != nil {
		t.Errorf("Handle of a cancelled run = %v, want nil", err)
	}
}

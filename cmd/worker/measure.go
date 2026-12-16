package main

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/sandbox"
	"github.com/malo-42/benchwatch/internal/store"
)

// Sandbox runs commands in isolation. *sandbox.Docker is one: each Exec
// creates a container and removes it.
type Sandbox interface {
	Exec(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)
	Close() error
}

// Runner compiles and runs benchmarks. bench.Runner is one.
type Runner interface {
	ListPackages(ctx context.Context, moduleDir, pattern string) ([]string, error)
	PackageDir(ctx context.Context, moduleDir, importPath string) (string, error)
	Compile(ctx context.Context, moduleDir, pkg, out string) (bench.Binary, error)
	Alternate(ctx context.Context, pairs []bench.Pair, rounds int, opts bench.RunOptions, progress func(round int)) (base, head []bench.Result, err error)
}

// Analyzer finds the probable causes of regressions. explain.Runner is one.
type Analyzer interface {
	Regressions(ctx context.Context, src explain.Sources, rows []bench.Row, logf func(string, ...any)) ([]explain.Explanation, error)
}

// Measurer runs the measure jobs. Its fields are set once in main; tests
// replace the sandbox, the runner and the analyzer with fakes.
type Measurer struct {
	Store       *store.Store
	NewSandbox  func(ctx context.Context, spec sandbox.Spec) (Sandbox, error)
	NewRunner   func(exec bench.ExecFunc) Runner
	NewAnalyzer func(exec bench.ExecFunc) Analyzer
	CloneURL    func(repo store.Repository) string // where git fetches the repository
	WorkDir     string                             // parent of the job directories
	CacheDir    string                             // Go module and build caches, shared by the jobs
	Image       string                             // image of the containers
	Limits      sandbox.Limits                     // resources of the containers
	User        string                             // uid:gid of the containers, who gets the job directories; empty: the user of the worker
	Timeout     time.Duration                      // maximum duration of a job
	Logger      *slog.Logger

	// GitEnv returns the environment of the git commands that fetch the
	// repository, with its credentials; nil fetches without any.
	GitEnv func(ctx context.Context, repo store.Repository) ([]string, error)
}

// errNoWork reports a job with nothing to do: it completes.
var errNoWork = errors.New("nothing to do")

// Handle runs a measure job: it measures the head and the base of the run
// alternately, compares them, explains the regressions and stores
// everything, then marks the run done. A problem of the measured code (it
// does not compile, a benchmark fails) fails the run and the job at once.
// Any other problem puts the run back in the queue while the job has
// attempts left, and fails it after the last one. Every change of the
// status of the run enqueues its publication on GitHub.
func (m *Measurer) Handle(ctx context.Context, job store.Job) error {
	var p queue.MeasurePayload
	if err := json.Unmarshal(job.Payload, &p); err != nil {
		return queue.Permanent(fmt.Errorf("payload: %w", err))
	}
	log := m.Logger.With("run", p.RunID)
	run, err := m.prepareRun(ctx, p.RunID)
	if errors.Is(err, errNoWork) {
		log.Info("run already over", "status", run.Status)
		return nil
	}
	if err != nil {
		return err
	}

	runCtx, cancel := context.WithTimeout(ctx, m.Timeout)
	defer cancel()
	err = m.measure(runCtx, run, p.MergeBase, log)
	if err == nil {
		return nil
	}
	if errors.Is(err, errNoWork) {
		log.Info("run cancelled while it was prepared")
		return nil
	}
	if ctx.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		// A benchmark that never ends would never end the next time either.
		err = queue.Permanent(fmt.Errorf("the run took longer than %v: %w", m.Timeout, err))
	}
	// The run follows the job: back in the queue if the job will be run
	// again, failed otherwise. The database is updated even if ctx ended.
	settle, done := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer done()
	final := errors.Is(err, queue.ErrPermanent) || job.Attempts >= job.MaxAttempts
	if ctx.Err() != nil {
		final = false // stopped by the shutdown: the job is given back
	}
	serr := m.Store.Tx(settle, func(q *store.Queries) error {
		var err2 error
		if final {
			_, err2 = q.FinishRun(settle, store.FinishRunParams{ID: run.ID, Status: "failed", Error: runError(err)})
		} else {
			_, err2 = q.ResetRun(settle, run.ID)
		}
		if errors.Is(err2, store.ErrNotFound) {
			return nil // the run did not start, or is already over
		}
		if err2 != nil {
			return err2
		}
		return queue.Publish(settle, q, run.ID)
	})
	return errors.Join(err, serr)
}

// prepareRun loads the run and makes sure it can start: a run left
// running by a worker that died is put back in the queue. A run already
// over gives errNoWork.
func (m *Measurer) prepareRun(ctx context.Context, id int64) (store.Run, error) {
	run, err := m.Store.GetRun(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return run, queue.Permanent(fmt.Errorf("run %d does not exist", id))
	}
	if err != nil {
		return run, err
	}
	switch run.Status {
	case "done", "failed", "cancelled":
		return run, errNoWork
	case "waiting":
		return run, queue.Permanent(fmt.Errorf("run %d waits for a maintainer's approval", id))
	case "running":
		if run, err = m.Store.ResetRun(ctx, id); err != nil {
			return run, err
		}
	}
	if run.BaseSHA == nil {
		return run, queue.Permanent(fmt.Errorf("run %d has no base commit", id))
	}
	return run, nil
}

// side is one version of a job.
type side struct {
	name      string // base or head
	sha       string
	dir       string     // module directory
	committed *time.Time // date of the commit, read by prepare; nil if unknown
}

// measure does the work of a run that is queued. With mergeBase, the base
// is the merge base of the base commit of the run and its commit.
func (m *Measurer) measure(ctx context.Context, run store.Run, mergeBase bool, log *slog.Logger) error {
	repo, err := m.Store.GetRepository(ctx, run.RepositoryID)
	if err != nil {
		return err
	}
	settings := repo.Settings.Resolved()
	jobDir, err := os.MkdirTemp(m.WorkDir, fmt.Sprintf("run-%d-", run.ID))
	if err != nil {
		return err
	}
	defer func() {
		if err := os.RemoveAll(jobDir); err != nil {
			log.Warn("job directory not removed", "dir", jobDir, "err", err)
		}
	}()
	if err := giveTo(jobDir, m.User); err != nil {
		return err
	}
	sides := []side{
		{name: "base", sha: *run.BaseSHA, dir: filepath.Join(jobDir, "base")},
		{name: "head", sha: run.CommitSHA, dir: filepath.Join(jobDir, "head")},
	}
	spec := sandbox.Spec{Image: m.Image, Mounts: []string{jobDir, m.CacheDir}, Limits: m.Limits, User: m.User}
	notify := func(ev store.RunEvent) { m.progress(ctx, run, ev) }

	// Phase 1, with network: fetch both commits and their modules.
	notify(store.RunEvent{Phase: store.PhaseFetching})
	online := spec
	online.Network, online.Env = true, sandbox.GoEnv(m.CacheDir, true)
	goVersion, err := withSandbox(ctx, m, online, func(sb Sandbox) (string, error) {
		return m.prepare(ctx, sb, repo, jobDir, sides, mergeBase, log)
	})
	if err != nil {
		return err
	}
	started := time.Now()
	err = m.Store.Tx(ctx, func(q *store.Queries) error {
		_, err := q.StartRun(ctx, store.StartRunParams{ID: run.ID, GoVersion: goVersion, BaseSHA: &sides[0].sha, CommittedAt: sides[1].committed})
		if errors.Is(err, store.ErrNotFound) {
			return errNoWork // cancelled by a newer commit in the meantime
		}
		if err != nil {
			return err
		}
		return queue.Publish(ctx, q, run.ID)
	})
	if err != nil {
		return err
	}

	// Phase 2, without network: compile, measure, explain.
	offline := spec
	offline.Env = sandbox.GoEnv(m.CacheDir, false)
	res, err := withSandbox(ctx, m, offline, func(sb Sandbox) (result, error) {
		return m.bench(ctx, sb, jobDir, sides, settings, notify, log)
	})
	if err != nil {
		return err
	}
	return m.save(ctx, run, repo, sides[0], goVersion, started, res)
}

// progress announces the phase of the measurement of run to the dashboard
// (store.SendRunEvent). It is best effort: a lost event never fails a job.
func (m *Measurer) progress(ctx context.Context, run store.Run, ev store.RunEvent) {
	ev.RunID, ev.RepositoryID = run.ID, run.RepositoryID
	if err := m.Store.SendRunEvent(ctx, ev); err != nil && ctx.Err() == nil {
		m.Logger.Warn("progress not sent", "run", run.ID, "phase", ev.Phase, "err", err)
	}
}

// withSandbox runs fn with a new sandbox, closed afterwards.
func withSandbox[T any](ctx context.Context, m *Measurer, spec sandbox.Spec, fn func(Sandbox) (T, error)) (T, error) {
	var zero T
	sb, err := m.NewSandbox(ctx, spec)
	if err != nil {
		return zero, err
	}
	out, err := fn(sb)
	if cerr := sb.Close(); cerr != nil {
		err = errors.Join(err, cerr)
	}
	return out, err
}

// prepare fetches the two commits into git worktrees and downloads their
// modules. It returns the Go version of the image. With mergeBase, it
// replaces the base by the merge base of the base and the head, found in
// the history of the commits.
func (m *Measurer) prepare(ctx context.Context, sb Sandbox, repo store.Repository, jobDir string, sides []side, mergeBase bool, log *slog.Logger) (string, error) {
	version, err := sb.Exec(ctx, jobDir, nil, "go", "env", "GOVERSION")
	if err != nil {
		return "", err
	}
	var env []string
	if m.GitEnv != nil {
		if env, err = m.GitEnv(ctx, repo); err != nil {
			return "", fmt.Errorf("credentials of %s/%s: %w", repo.Owner, repo.Name, err)
		}
	}
	src := filepath.Join(jobDir, "src")
	git := func(args ...string) ([]byte, error) {
		return sb.Exec(ctx, jobDir, env, "git", append([]string{"-C", src}, args...)...)
	}
	log.Info("fetching", "repo", repo.Owner+"/"+repo.Name, "base", sides[0].sha, "head", sides[1].sha)
	if _, err := sb.Exec(ctx, jobDir, nil, "git", "init", "--quiet", src); err != nil {
		return "", err
	}
	if _, err := git("remote", "add", "origin", m.CloneURL(repo)); err != nil {
		return "", err
	}
	// A commit can be fetched by its hash, even one that only a pull
	// request references. The history of the commits, without their files
	// (a "treeless" partial clone), is enough to find the merge base; git
	// fetches the files of the two worktrees on demand.
	if _, err := git("fetch", "--quiet", "--filter=tree:0", "origin", sides[0].sha, sides[1].sha); err != nil {
		return "", err
	}
	if mergeBase {
		out, err := git("merge-base", sides[0].sha, sides[1].sha)
		if err != nil {
			return "", queue.Permanent(fmt.Errorf("%s and %s have no common ancestor: %w", sides[0].sha, sides[1].sha, err))
		}
		base := strings.TrimSpace(string(out))
		if base != sides[0].sha {
			log.Info("merge base", "base", base)
		}
		sides[0].sha = base
	}
	if sides[0].sha == sides[1].sha {
		return "", queue.Permanent(fmt.Errorf("nothing to compare: the base is the commit %s itself", sides[1].sha))
	}
	for i, s := range sides {
		if _, err := git("worktree", "add", "--quiet", "--detach", s.dir, s.sha); err != nil {
			return "", err
		}
		// The date of the commit orders the history of the benchmarks. A
		// date that cannot be read only leaves the run in the order of
		// its measurement.
		if out, err := git("show", "--no-patch", "--format=%cI", s.sha); err != nil {
			log.Warn("commit date not read", "commit", s.sha, "err", err)
		} else if t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(out))); err != nil {
			log.Warn("commit date not read", "commit", s.sha, "err", err)
		} else {
			sides[i].committed = &t
		}
		if _, err := os.Stat(filepath.Join(s.dir, "go.mod")); err != nil {
			return "", queue.Permanent(fmt.Errorf("%s (%s) is not a Go module: no go.mod at the root", s.name, s.sha))
		}
		if _, err := sb.Exec(ctx, s.dir, nil, "go", "mod", "download"); err != nil {
			return "", failure(err)
		}
	}
	return strings.TrimSpace(string(version)), nil
}

// result is what the offline phase measured.
type result struct {
	base, head []bench.Result
	rows       []bench.Row
	why        []explain.Explanation
}

// bench compiles the test binaries of the packages common to both
// versions, measures them alternately, compares them and explains the
// regressions. notify announces each phase.
func (m *Measurer) bench(ctx context.Context, sb Sandbox, jobDir string, sides []side, settings store.Settings, notify func(store.RunEvent), log *slog.Logger) (result, error) {
	notify(store.RunEvent{Phase: store.PhaseCompiling})
	runner := m.NewRunner(sb.Exec)
	var lists [2][]string
	for i, s := range sides {
		pkgs, err := runner.ListPackages(ctx, s.dir, settings.Packages)
		if err != nil {
			return result{}, failure(err)
		}
		lists[i] = pkgs
	}
	var pairs []bench.Pair
	byPkg := make(map[string]bench.Pair)
	for i, pkg := range lists[1] {
		if !slices.Contains(lists[0], pkg) {
			continue
		}
		var bins [2]bench.Binary
		for j, s := range sides {
			out := filepath.Join(jobDir, "bin", s.name, fmt.Sprintf("%03d.test", i))
			b, err := runner.Compile(ctx, s.dir, pkg, out)
			if err != nil {
				return result{}, failure(err)
			}
			bins[j] = b
		}
		pair := bench.Pair{Base: bins[0], Head: bins[1]}
		pairs = append(pairs, pair)
		byPkg[pkg] = pair
	}
	if len(pairs) == 0 {
		return result{}, queue.Permanent(errors.New("no package with tests in both versions"))
	}

	opts := bench.RunOptions{Bench: settings.Bench}
	if m.Limits.CPUSet != "" {
		// Go does not always read the cpuset of its container.
		if opts.Procs, _ = sandbox.CPUCount(m.Limits.CPUSet); opts.Procs == 0 {
			opts.Procs = 1
		}
	}
	log.Info("measuring", "packages", len(pairs), "rounds", settings.Count)
	base, head, err := runner.Alternate(ctx, pairs, settings.Count, opts, func(round int) {
		log.Debug("round", "n", round, "of", settings.Count)
		notify(store.RunEvent{Phase: store.PhaseMeasuring, Round: round, Rounds: settings.Count})
	})
	if err != nil {
		return result{}, failure(err)
	}
	rows := bench.CompareResults(base, head, settings.Alpha, settings.Threshold)
	if err := m.markModified(ctx, runner, sides, slices.Sorted(maps.Keys(byPkg)), rows); err != nil {
		return result{}, err
	}

	notify(store.RunEvent{Phase: store.PhaseExplaining})
	analyzer := m.NewAnalyzer(sb.Exec)
	why, err := analyzer.Regressions(ctx, explain.Sources{
		BaseModule: sides[0].dir, HeadModule: sides[1].dir, Pairs: byPkg, WorkDir: filepath.Join(jobDir, "why"),
	}, rows, func(format string, args ...any) { log.Debug(fmt.Sprintf(format, args...)) })
	if err != nil {
		if ctx.Err() != nil {
			return result{}, err
		}
		// The verdicts stand without their causes.
		log.Warn("regressions not explained", "err", err)
		why = nil
	}
	return result{base: base, head: head, rows: rows, why: why}, nil
}

// markModified replaces the verdict of the rows whose benchmark function,
// or the testdata directory of its package, differs between the versions:
// their comparison is not reliable. Sources are only parsed, never run.
func (m *Measurer) markModified(ctx context.Context, runner Runner, sides []side, pkgs []string, rows []bench.Row) error {
	for _, pkg := range pkgs {
		var dirs [2]string
		for i, s := range sides {
			dir, err := runner.PackageDir(ctx, s.dir, pkg)
			if err != nil {
				return failure(err)
			}
			dirs[i] = dir
		}
		base, err := explain.PackageSources(dirs[0], true)
		if err != nil {
			return queue.Permanent(err)
		}
		head, err := explain.PackageSources(dirs[1], true)
		if err != nil {
			return queue.Permanent(err)
		}
		changed := explain.ChangedFuncs(base, head)
		sameData, err := explain.SameTree(filepath.Join(dirs[0], "testdata"), filepath.Join(dirs[1], "testdata"))
		if err != nil {
			return err
		}
		for i := range rows {
			r := &rows[i]
			if r.Package != pkg {
				continue
			}
			if !sameData || slices.Contains(changed, "Benchmark"+bench.BenchFunc(r.Name)) {
				r.Verdict, r.Note = bench.VerdictModified, bench.NoteModified
			}
		}
	}
	return nil
}

// save stores the base run, the samples of both runs, the comparisons with
// their causes, marks the run done and enqueues its publication, in one
// transaction.
func (m *Measurer) save(ctx context.Context, run store.Run, repo store.Repository, base side, goVersion string, started time.Time, res result) error {
	return m.Store.Tx(ctx, func(q *store.Queries) error {
		baseRun, err := q.RecordRun(ctx, store.RecordRunParams{
			RepositoryID: repo.ID, CommitSHA: base.sha, GoVersion: goVersion, StartedAt: &started, CommittedAt: base.committed,
		})
		if err != nil {
			return err
		}
		for _, s := range []struct {
			id      int64
			results []bench.Result
		}{{baseRun.ID, res.base}, {run.ID, res.head}} {
			if _, err := q.InsertSamples(ctx, samples(s.id, s.results)); err != nil {
				return err
			}
		}
		for _, row := range res.rows {
			if _, err := q.SaveComparison(ctx, comparison(run.ID, baseRun.ID, row), findings(row, res.why)); err != nil {
				return err
			}
		}
		if _, err := q.FinishRun(ctx, store.FinishRunParams{ID: run.ID, Status: "done"}); err != nil {
			return err
		}
		return queue.Publish(ctx, q, run.ID)
	})
}

// samples turns results into rows of samples: the k-th result of a
// benchmark is its iteration k, since Alternate runs each benchmark once
// per round.
func samples(runID int64, results []bench.Result) []store.InsertSamplesParams {
	seen := make(map[string]int32)
	rows := make([]store.InsertSamplesParams, 0, len(results))
	for _, r := range results {
		key := r.Package + " " + r.FullName()
		s := store.InsertSamplesParams{
			RunID: runID, Package: r.Package, Benchmark: r.FullName(), Iteration: seen[key], NsPerOp: r.Metrics["ns/op"],
		}
		seen[key]++
		if v, ok := r.Metrics["B/op"]; ok {
			s.BytesPerOp = &v
		}
		if v, ok := r.Metrics["allocs/op"]; ok {
			s.AllocsPerOp = &v
		}
		rows = append(rows, s)
	}
	return rows
}

// comparison turns a report row into a comparison.
func comparison(headRun, baseRun int64, r bench.Row) store.CreateComparisonParams {
	c := store.CreateComparisonParams{
		HeadRunID: headRun, BaseRunID: baseRun, Package: r.Package, Benchmark: r.Name, Unit: r.Unit,
		BaseMedian: r.Base, HeadMedian: r.Head, Verdict: r.Verdict,
	}
	if r.Verdict != bench.VerdictUnknown && r.Base != 0 {
		delta := (r.Head - r.Base) / r.Base * 100
		p := r.P
		c.DeltaPct, c.PValue = &delta, &p
	}
	return c
}

// findings returns the probable causes of row found in why.
func findings(r bench.Row, why []explain.Explanation) []store.InsertFindingsParams {
	var out []store.InsertFindingsParams
	for _, e := range why {
		if e.Package != r.Package || e.Name != r.Name || e.Unit != r.Unit {
			continue
		}
		for _, f := range e.Findings {
			out = append(out, store.InsertFindingsParams{
				Kind: f.Kind, File: f.File, Line: int32(f.Line), Function: f.Func, Detail: f.Detail, Score: f.Score,
			})
		}
	}
	return out
}

// failure marks the failures of the measured code (it does not compile, a
// test binary fails: the command exited with an error, in a container or
// not) as permanent: running the job again would fail the same way. Other
// errors, like an unreachable Docker, may pass and are retried.
func failure(err error) error {
	if errors.Is(err, sandbox.ErrExit) || errors.As(err, new(*exec.ExitError)) ||
		errors.Is(err, bench.ErrNoBenchmarks) || errors.Is(err, bench.ErrMalformed) {
		return queue.Permanent(err)
	}
	return err
}

// runError returns the message stored with a failed run: the error,
// without the mark of a permanent failure, followed by the end of the
// output of the command that failed, if the error has it.
func runError(err error) string {
	msg := strings.TrimPrefix(err.Error(), queue.ErrPermanent.Error()+": ")
	if cmdErr, ok := errors.AsType[*bench.CmdError](err); ok && strings.TrimSpace(cmdErr.Output) != "" {
		lines := strings.Split(strings.TrimSpace(cmdErr.Output), "\n")
		msg += "\n" + strings.Join(lines[max(0, len(lines)-20):], "\n")
	}
	const maxLen = 4096
	if len(msg) > maxLen {
		msg = strings.ToValidUTF8(msg[:maxLen], "")
	}
	return msg
}

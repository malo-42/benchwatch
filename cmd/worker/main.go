// Worker runs the benchwatch measurement jobs: it takes them from the queue
// in PostgreSQL, measures each version in Docker containers, compares and
// explains, and stores the results.
//
// Configuration comes from environment variables (see internal/config):
// DATABASE_URL is required. With a GitHub App, it publishes a check run
// for each run and a comment on each pull request, and fetches private
// repositories with a token of the App. SIGTERM or Ctrl+C stops it
// gracefully.
//
// Its metrics, profiles and health checks are served on a private address,
// BENCHWATCH_ADMIN_ADDR (see internal/admin and docs/operations.md). It is
// ready once Docker, the image and the directories have been checked, while
// PostgreSQL and Docker answer.
//
// Usage:
//
//	worker               run the jobs
//	worker -version      print the version
//	worker -healthcheck  exit with 0 if the worker of this environment is ready
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"sync/atomic"
	"syscall"

	"golang.org/x/sync/errgroup"

	"github.com/malo-42/benchwatch/internal/admin"
	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/config"
	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/sandbox"
	"github.com/malo-42/benchwatch/internal/store"
)

// githubWorkers is the number of jobs that talk to GitHub at the same
// time.
const githubWorkers = 2

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run starts the worker and returns its exit code: 0 after a graceful
// stop, 2 for a bad configuration or bad arguments, 1 for any other
// error. With -version or -healthcheck, it does that instead.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("worker", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	healthcheck := flags.Bool("healthcheck", false, "exit with 0 if the worker that runs with this environment is ready, 1 otherwise")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "worker: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	version, commit := admin.Version()
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "worker %s (commit %s, %s)\n", version, commit, runtime.Version())
		return 0
	}

	cfg, err := config.LoadWorker(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "worker: %v\n", err) // nowhere else to report it
		return 2
	}
	if *healthcheck {
		return probe(ctx, cfg.AdminAddr, stderr)
	}
	log := cfg.Logger(stderr)
	log.Info("starting", "version", version, "commit", commit, "go", runtime.Version())

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		log.Error("database", "err", err)
		return 1
	}
	defer st.Close()

	metrics := admin.NewRegistry()
	jobMetrics := queue.NewMetrics(metrics)
	metrics.MustRegister(queue.NewCollector(st.Queries, queue.KindMeasure, queue.KindPublish, queue.KindApprove))

	g, gctx := errgroup.WithContext(ctx)
	var started atomic.Bool // Docker, the image and the directories are checked
	if cfg.AdminAddr != "" {
		h := admin.Handler(metrics, func(ctx context.Context) error {
			if !started.Load() {
				return errors.New("starting: checking Docker, the image and the directories")
			}
			if err := st.Ping(ctx); err != nil {
				return fmt.Errorf("database: %w", err)
			}
			return sandbox.Ping(ctx)
		}, log)
		g.Go(func() error { return admin.Serve(gctx, cfg.AdminAddr, h, log) })
	}
	g.Go(func() error {
		pools, err := start(gctx, cfg, st, jobMetrics, log)
		if err != nil {
			return err
		}
		started.Store(true)
		var pg errgroup.Group
		for _, pool := range pools {
			pg.Go(func() error { return pool.Run(gctx) })
		}
		return pg.Wait()
	})
	if err := g.Wait(); err != nil {
		log.Error("worker stopped", "err", err)
		return 1
	}
	return 0
}

// start migrates the database, prepares the directories and the sandbox,
// and returns the pools of the worker: the measurements, one at a time by
// default for stable numbers, and the calls to GitHub, which must not wait
// behind them.
func start(ctx context.Context, cfg config.Worker, st *store.Store, metrics *queue.Metrics, log *slog.Logger) ([]*queue.Pool, error) {
	applied, err := st.Migrate(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrations: %w", err)
	}
	if len(applied) > 0 {
		log.Info("migrations applied", "names", applied)
	}
	for _, dir := range []string{cfg.WorkDir, cfg.CacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}
	if err := giveTo(cfg.CacheDir, cfg.SandboxUser); err != nil {
		return nil, err
	}
	limits := sandbox.Limits{CPUSet: cfg.CPUSet, MemoryBytes: cfg.MemoryMB << 20, Pids: cfg.Pids}
	spec := sandbox.Spec{Image: cfg.Image, Limits: limits, User: cfg.SandboxUser}
	if err := startSandbox(ctx, spec, cfg.WorkDir, cfg.CacheDir, log.Info); err != nil {
		return nil, err
	}

	m := &Measurer{
		Store: st,
		NewSandbox: func(ctx context.Context, spec sandbox.Spec) (Sandbox, error) {
			return sandbox.New(ctx, spec)
		},
		NewRunner:   func(exec bench.ExecFunc) Runner { return bench.Runner{Exec: exec} },
		NewAnalyzer: func(exec bench.ExecFunc) Analyzer { return explain.Runner{Exec: exec} },
		CloneURL:    func(r store.Repository) string { return cfg.RepoURL(r.Owner, r.Name) },
		WorkDir:     cfg.WorkDir,
		CacheDir:    cfg.CacheDir,
		Image:       cfg.Image,
		Limits:      limits,
		User:        cfg.SandboxUser,
		Timeout:     cfg.Timeout,
		Logger:      log,
	}
	var app *github.App
	if cfg.GitHub.Enabled() {
		app = &github.App{ClientID: cfg.GitHub.ClientID, Key: cfg.GitHub.PrivateKey, BaseURL: cfg.GitHub.APIURL}
	}
	if cfg.GitAuth() {
		m.GitEnv = appGitEnv(app, cfg.GitHub.WebURL)
	}
	publisher := &Publisher{Store: st, Logger: log, PublicURL: cfg.PublicURL}
	if app != nil {
		publisher.Installation = app.Installation
	} else {
		log.Info("no GitHub App: check runs and comments are not published")
	}
	return []*queue.Pool{{
		Queue:   queue.New(st.Queries, cfg.ID),
		DB:      st.Pool(),
		Kinds:   []string{queue.KindMeasure},
		Handler: m.Handle,
		Workers: cfg.Workers,
		Grace:   cfg.Grace,
		Logger:  log,
		Metrics: metrics,
	}, {
		Queue:   queue.New(st.Queries, cfg.ID),
		DB:      st.Pool(),
		Kinds:   []string{queue.KindPublish, queue.KindApprove},
		Handler: publisher.Handle,
		Workers: githubWorkers,
		Grace:   cfg.Grace,
		Logger:  log,
		Metrics: metrics,
	}}, nil
}

// probe asks the readiness of the worker whose admin server listens on
// addr, on this machine: the health check of the Docker image, which has
// no curl.
func probe(ctx context.Context, addr string, stderr io.Writer) int {
	if addr == "" {
		_, _ = fmt.Fprintln(stderr, "worker: -healthcheck needs the admin server, which BENCHWATCH_ADMIN_ADDR=off turns off")
		return 2
	}
	url, err := admin.LocalURL(addr, "/readyz")
	if err == nil {
		err = admin.Probe(ctx, url)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "worker: %v\n", err)
		return 1
	}
	return 0
}

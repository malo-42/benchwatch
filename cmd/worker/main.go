// Worker runs the benchwatch measurement jobs: it takes them from the queue
// in PostgreSQL, measures each version in Docker containers, compares and
// explains, and stores the results.
//
// Configuration comes from environment variables (see internal/config):
// DATABASE_URL is required. With a GitHub App, it publishes a check run
// for each run and a comment on each pull request, and fetches private
// repositories with a token of the App. SIGTERM or Ctrl+C stops it
// gracefully.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/sync/errgroup"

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
	code := run(ctx, os.Getenv, os.Stderr)
	stop()
	os.Exit(code)
}

// run starts the worker and returns its exit code: 0 after a graceful
// stop, 2 for a bad configuration, 1 for any other startup error.
func run(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	cfg, err := config.LoadWorker(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "worker: %v\n", err) // nowhere else to report it
		return 2
	}
	log := cfg.Logger(stderr)
	fail := func(msg string, err error) int {
		log.Error(msg, "err", err)
		return 1
	}

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return fail("database", err)
	}
	defer st.Close()
	applied, err := st.Migrate(ctx)
	if err != nil {
		return fail("migrations", err)
	}
	if len(applied) > 0 {
		log.Info("migrations applied", "names", applied)
	}

	for _, dir := range []string{cfg.WorkDir, cfg.CacheDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fail("directories", err)
		}
	}
	limits := sandbox.Limits{CPUSet: cfg.CPUSet, MemoryBytes: cfg.MemoryMB << 20, Pids: cfg.Pids}
	if err := startSandbox(ctx, cfg.Image, limits, log.Info); err != nil {
		return fail("sandbox", err)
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

	// Two pools: the measurements, one at a time by default for stable
	// numbers, and the calls to GitHub, which must not wait behind them.
	pools := []*queue.Pool{{
		Queue:   queue.New(st.Queries, cfg.ID),
		DB:      st.Pool(),
		Kinds:   []string{queue.KindMeasure},
		Handler: m.Handle,
		Workers: cfg.Workers,
		Grace:   cfg.Grace,
		Logger:  log,
	}, {
		Queue:   queue.New(st.Queries, cfg.ID),
		DB:      st.Pool(),
		Kinds:   []string{queue.KindPublish, queue.KindApprove},
		Handler: publisher.Handle,
		Workers: githubWorkers,
		Grace:   cfg.Grace,
		Logger:  log,
	}}
	g, gctx := errgroup.WithContext(ctx)
	for _, pool := range pools {
		g.Go(func() error { return pool.Run(gctx) })
	}
	if err := g.Wait(); err != nil {
		return fail("pool", err)
	}
	return 0
}

// startSandbox checks the sandbox settings and Docker, removes the
// containers a killed worker left behind, and pulls the image if needed.
func startSandbox(ctx context.Context, image string, limits sandbox.Limits, logf func(string, ...any)) (err error) {
	d, err := sandbox.New(ctx, sandbox.Spec{Image: image, Limits: limits})
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, d.Close()) }()
	n, err := d.Prune(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		logf("orphan containers removed", "count", n)
	}
	logf("checking image", "image", image)
	return d.EnsureImage(ctx)
}

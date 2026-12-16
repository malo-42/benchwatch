// Api serves the REST API of benchwatch (see internal/httpapi and
// docs/api.md) and its dashboard, embedded in the binary (see web and
// docs/dashboard.md). With a GitHub App, it also receives the webhooks of
// the App and signs users in with GitHub (see docs/github-app.md).
//
// Configuration comes from environment variables (see internal/config):
// DATABASE_URL is required. SIGTERM or Ctrl+C stops it gracefully: it stops
// accepting connections and lets the running requests finish.
//
// Its metrics, profiles and health checks are served on a private address,
// BENCHWATCH_ADMIN_ADDR (see internal/admin and docs/operations.md).
//
// Usage:
//
//	api               serve
//	api -version      print the version
//	api -healthcheck  exit with 0 if the API of this environment is ready
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/malo-42/benchwatch/internal/admin"
	"github.com/malo-42/benchwatch/internal/config"
	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/httpapi"
	"github.com/malo-42/benchwatch/internal/store"
	"github.com/malo-42/benchwatch/web"
)

// githubTimeout bounds each call to GitHub during a sign-in.
const githubTimeout = 10 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// run serves the API until ctx ends and returns the exit code: 0 after a
// graceful stop, 2 for a bad configuration or bad arguments, 1 for any
// other error. With -version or -healthcheck, it does that instead.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("api", flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	healthcheck := flags.Bool("healthcheck", false, "exit with 0 if the API that runs with this environment is ready, 1 otherwise")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "api: unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	version, commit := admin.Version()
	if *showVersion {
		_, _ = fmt.Fprintf(stdout, "api %s (commit %s, %s)\n", version, commit, runtime.Version())
		return 0
	}

	cfg, err := config.LoadAPI(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "api: %v\n", err) // nowhere else to report it
		return 2
	}
	if *healthcheck {
		return probe(ctx, cfg.Addr, stderr)
	}
	log := cfg.Logger(stderr)
	fail := func(msg string, err error) int {
		log.Error(msg, "err", err)
		return 1
	}
	log.Info("starting", "version", version, "commit", commit, "go", runtime.Version())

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

	metrics := admin.NewRegistry()
	apiCfg := httpapi.Config{
		Metrics:       metrics,
		SessionTTL:    cfg.SessionTTL,
		SecureCookies: cfg.SecureCookies(),
		RateLimit:     cfg.RateLimit,
		RateBurst:     cfg.RateBurst,
		TrustProxy:    cfg.TrustProxy,
		Web:           web.Dist(),
	}
	if gh := cfg.GitHub; gh.Enabled() {
		apiCfg.WebhookSecret = []byte(gh.WebhookSecret)
		apiCfg.OAuth = &github.OAuth{
			ClientID: gh.ClientID, ClientSecret: gh.ClientSecret, RedirectURL: cfg.PublicURL + "/auth/callback",
			WebURL: gh.WebURL, APIURL: gh.APIURL, HTTP: &http.Client{Timeout: githubTimeout},
		}
		log.Info("GitHub App", "client_id", gh.ClientID, "webhook", cfg.PublicURL+"/webhooks/github", "callback", apiCfg.OAuth.RedirectURL)
	} else {
		log.Info("no GitHub App: webhooks and sign-in answer 503")
	}
	api := httpapi.New(st, apiCfg, log)
	srv := httpapi.NewHTTPServer(cfg.Addr, api.Handler(), log)
	srv.RegisterOnShutdown(api.CloseStreams) // Shutdown would wait for the event streams
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", cfg.Addr)
	if err != nil {
		return fail("listen", err)
	}
	log.Info("listening", "addr", ln.Addr().String(), "public_url", cfg.PublicURL)

	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	})
	g.Go(func() error {
		<-gctx.Done()
		log.Info("shutting down", "grace", cfg.Grace)
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cfg.Grace)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			log.Warn("requests cut after the grace period", "err", err)
			return srv.Close()
		}
		return nil
	})
	g.Go(func() error {
		api.CleanSessions(gctx)
		return nil
	})
	g.Go(func() error {
		api.ListenEvents(gctx)
		return nil
	})
	if cfg.AdminAddr != "" {
		h := admin.Handler(metrics, st.Ping, log)
		g.Go(func() error { return admin.Serve(gctx, cfg.AdminAddr, h, log) })
	}
	if err := g.Wait(); err != nil {
		return fail("server", err)
	}
	log.Info("server stopped")
	return 0
}

// probe asks the readiness of the API that listens on addr, on this
// machine: the health check of the Docker image, which has no curl.
func probe(ctx context.Context, addr string, stderr io.Writer) int {
	url, err := admin.LocalURL(addr, "/readyz")
	if err == nil {
		err = admin.Probe(ctx, url)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "api: %v\n", err)
		return 1
	}
	return 0
}

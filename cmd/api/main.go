// Api serves the REST API of benchwatch (see internal/httpapi and
// docs/api.md) and its dashboard, embedded in the binary (see web and
// docs/dashboard.md). With a GitHub App, it also receives the webhooks of
// the App and signs users in with GitHub (see docs/github-app.md).
//
// Configuration comes from environment variables (see internal/config):
// DATABASE_URL is required. SIGTERM or Ctrl+C stops it gracefully: it stops
// accepting connections and lets the running requests finish.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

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
	code := run(ctx, os.Getenv, os.Stderr)
	stop()
	os.Exit(code)
}

// run serves the API until ctx ends and returns the exit code: 0 after a
// graceful stop, 2 for a bad configuration, 1 for any other error.
func run(ctx context.Context, getenv func(string) string, stderr io.Writer) int {
	cfg, err := config.LoadAPI(getenv)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "api: %v\n", err) // nowhere else to report it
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

	apiCfg := httpapi.Config{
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
	if err := g.Wait(); err != nil {
		return fail("server", err)
	}
	log.Info("server stopped")
	return 0
}

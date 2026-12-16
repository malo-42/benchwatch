package httpapi

import (
	"context"
	_ "embed"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/store"
)

// Config holds the settings of the API that do not come from its
// dependencies.
type Config struct {
	SessionTTL     time.Duration // lifetime of a session
	SecureCookies  bool          // send the session cookie over HTTPS only
	RateLimit      float64       // requests per second allowed to one client on /api
	RateBurst      int           // requests one client may send at once
	TrustProxy     bool          // the client address is the last one of X-Forwarded-For
	RequestTimeout time.Duration // maximum duration of an API request; 0: DefaultRequestTimeout

	// The GitHub App. Without it, webhooks and sign-in answer 503.
	WebhookSecret []byte        // secret of the webhook, to check the signature of the deliveries
	OAuth         *github.OAuth // signs users in with GitHub

	// Web holds the files of the dashboard (web.Dist()), served on every
	// path outside the API. nil: no dashboard.
	Web fs.FS

	// Metrics is where New registers the metrics of the API (see
	// metrics.go). nil: no metrics.
	Metrics prometheus.Registerer
}

// DefaultRequestTimeout bounds the work of one API request, database
// queries included.
const DefaultRequestTimeout = 10 * time.Second

// Server is the REST API. Create it with New and serve Handler.
type Server struct {
	store   *store.Store
	cfg     Config
	log     *slog.Logger
	limiter *limiter
	cop     *http.CrossOriginProtection
	mux     *http.ServeMux
	hub     *hub     // the events of the runs, for the event streams
	metrics *metrics // nil without Config.Metrics
}

// New returns the API backed by st.
func New(st *store.Store, cfg Config, log *slog.Logger) *Server {
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = DefaultRequestTimeout
	}
	s := &Server{
		store: st, cfg: cfg, log: log,
		limiter: newLimiter(cfg.RateLimit, cfg.RateBurst),
		cop:     http.NewCrossOriginProtection(),
		mux:     http.NewServeMux(),
		hub:     newHub(st, log),
	}
	if cfg.Metrics != nil {
		s.metrics = newMetrics(cfg.Metrics, s.hub)
	}
	s.cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, r, s.log, errorf(http.StatusForbidden, CodeForbidden, "cross-origin requests are not allowed"))
	}))
	for _, rt := range s.routes() {
		s.mux.Handle(rt.pattern(), s.wrap(rt))
	}
	return s
}

// access says what a route requires.
type access int

const (
	public  access = iota // anyone: health checks
	limited               // anyone, rate limited
	signed                // a session, rate limited, protected from cross-origin requests
	hook                  // GitHub, which signs its deliveries; not rate limited
	stream                // like signed, without the request timeout: a long-lived stream
)

type route struct {
	method, path string
	access       access
	handler      handlerFunc
}

func (rt route) pattern() string { return rt.method + " " + rt.path }

// routes lists every route of the API. openapi.json documents each of
// them, and a test checks it.
func (s *Server) routes() []route {
	return []route{
		{"GET", "/healthz", public, s.healthz},
		{"GET", "/readyz", public, s.readyz},
		{"GET", "/api/openapi.json", limited, serveOpenAPI},
		{"POST", "/webhooks/github", hook, s.webhook},
		{"GET", "/auth/login", limited, s.login},
		{"GET", "/auth/callback", limited, s.callback},
		{"GET", "/api/me", signed, s.me},
		{"POST", "/api/logout", signed, s.logout},
		{"GET", "/api/repos", signed, s.listRepos},
		{"GET", "/api/repos/{id}", signed, s.getRepo},
		{"PATCH", "/api/repos/{id}/settings", signed, s.updateSettings},
		{"GET", "/api/repos/{id}/benchmarks", signed, s.listBenchmarks},
		{"GET", "/api/repos/{id}/benchmarks/{name}/history", signed, s.benchmarkHistory},
		{"GET", "/api/repos/{id}/runs", signed, s.listRuns},
		{"POST", "/api/repos/{id}/runs", signed, s.createRun},
		{"GET", "/api/runs/{id}", signed, s.getRun},
		{"GET", "/api/comparisons/{id}", signed, s.getComparison},
		{"GET", "/api/runs/{id}/events", stream, s.runEvents},
	}
}

// handlerFunc is the signature of the handlers: they write a successful
// response themselves and return any error, which becomes the error
// response.
type handlerFunc func(w http.ResponseWriter, r *http.Request) error

// wrap adds to a route the middlewares that its access requires, from the
// outside in: rate limit, cross-origin protection, timeout, session. A
// webhook only gets the timeout.
func (s *Server) wrap(rt route) http.Handler {
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := rt.handler(w, r); err != nil {
			writeError(w, r, s.log, err)
		}
	})
	switch rt.access {
	case signed:
		h = s.authenticate(h)
		h = withTimeout(s.cfg.RequestTimeout, h)
		h = s.cop.Handler(h)
	case stream:
		h = s.authenticate(h)
		h = s.cop.Handler(h)
	}
	if rt.access == hook {
		h = withTimeout(s.cfg.RequestTimeout, h)
	}
	if rt.access == limited || rt.access == signed || rt.access == stream {
		h = limit(s.limiter, s.cfg.TrustProxy, s.log, h)
	}
	return h
}

// Handler returns the handler of the whole API: every request gets an ID,
// a log line and panic recovery, then goes to its route. A GET outside the
// API that no route matches gets the dashboard, when there is one; any
// other request that no route matches gets a JSON error, like every other
// error.
func (s *Server) Handler() http.Handler {
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := s.mux.Handler(r); pattern == "" {
			if s.cfg.Web != nil && (r.Method == http.MethodGet || r.Method == http.MethodHead) && !apiPath(r.URL.Path) {
				requestInfo(r.Context()).route = routeWeb
				s.serveWeb(w, r)
				return
			}
			s.noRoute(w, r)
			return
		}
		s.mux.ServeHTTP(w, r)
	})
	return withRequestID(logRequests(s.log, s.metrics, recoverPanics(s.log, router)))
}

// noRoute answers a request that matches no route with the status that the
// mux would send, 404 or 405 with its Allow header, as a JSON error.
func (s *Server) noRoute(w http.ResponseWriter, r *http.Request) {
	h, _ := s.mux.Handler(r)
	probe := &headerProbe{header: make(http.Header)}
	h.ServeHTTP(probe, r)
	if probe.status == http.StatusMethodNotAllowed {
		w.Header().Set("Allow", probe.header.Get("Allow"))
		writeError(w, r, s.log, errorf(http.StatusMethodNotAllowed, CodeMethodNotAllowed,
			"%s is not allowed on %s; allowed: %s", r.Method, r.URL.Path, probe.header.Get("Allow")))
		return
	}
	writeError(w, r, s.log, notFound("no route for %s %s", r.Method, r.URL.Path))
}

// headerProbe is a ResponseWriter that only keeps the status and headers.
type headerProbe struct {
	header http.Header
	status int
}

func (p *headerProbe) Header() http.Header         { return p.header }
func (p *headerProbe) WriteHeader(status int)      { p.status = status }
func (p *headerProbe) Write(b []byte) (int, error) { return len(b), nil }

// NewHTTPServer returns an http.Server for h with timeouts, so that slow or
// idle clients cannot hold connections forever.
func NewHTTPServer(addr string, h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// healthz reports that the process is alive.
func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) error {
	return writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// readyz reports whether the API can serve requests: the database answers
// within 2 seconds.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) error {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		s.log.WarnContext(r.Context(), "not ready", "err", err)
		return writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "database": "unreachable"})
	}
	return writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "ok"})
}

//go:embed openapi.json
var openapi []byte

// serveOpenAPI serves the description of the API.
func serveOpenAPI(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(openapi)
	return nil
}

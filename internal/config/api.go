package config

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// API is the configuration of cmd/api.
type API struct {
	Common
	Addr       string        // BENCHWATCH_ADDR: address to listen on; default :8080
	PublicURL  string        // BENCHWATCH_PUBLIC_URL: the origin users open, http(s)://host[:port] without a path; default http://localhost:8080
	SessionTTL time.Duration // BENCHWATCH_SESSION_TTL: lifetime of a session, 1h to 8760h; default 720h (30 days)
	RateLimit  float64       // BENCHWATCH_RATE_LIMIT: requests per second allowed to one client on /api, 0.1 to 10000; default 20
	RateBurst  int           // BENCHWATCH_RATE_BURST: requests a client may send at once, 1 to 100000; default 40
	TrustProxy bool          // BENCHWATCH_TRUST_PROXY: take the client address from X-Forwarded-For; default false
	Grace      time.Duration // BENCHWATCH_SHUTDOWN_GRACE: time given to running requests on SIGTERM; default 30s
	GitHub     GitHub        // the GitHub App: webhooks and sign-in
}

// LoadAPI reads the configuration of the API with getenv, like LoadWorker.
func LoadAPI(getenv func(string) string) (API, error) {
	r := reader{getenv: getenv}
	a := API{
		Common:     r.common(),
		Addr:       r.str("BENCHWATCH_ADDR", ":8080"),
		PublicURL:  r.publicURL("http://localhost:8080"),
		SessionTTL: r.duration("BENCHWATCH_SESSION_TTL", 30*24*time.Hour),
		RateLimit:  r.float("BENCHWATCH_RATE_LIMIT", 20, 0.1, 10000),
		RateBurst:  int(r.integer("BENCHWATCH_RATE_BURST", 40, 1, 100000)),
		TrustProxy: r.boolean("BENCHWATCH_TRUST_PROXY", false),
		Grace:      r.duration("BENCHWATCH_SHUTDOWN_GRACE", 30*time.Second),
		GitHub:     r.github(true),
	}
	a.AdminAddr = r.adminAddr("localhost:6060")
	// Port 0 is a free port, a different one for each server.
	if a.AdminAddr != "" && a.AdminAddr == a.Addr && !strings.HasSuffix(a.Addr, ":0") {
		r.bad("BENCHWATCH_ADMIN_ADDR", "must differ from BENCHWATCH_ADDR, %q", a.Addr)
	}
	if a.SessionTTL < time.Hour || a.SessionTTL > 365*24*time.Hour {
		r.bad("BENCHWATCH_SESSION_TTL", "must be between 1h and 8760h, not %v", a.SessionTTL)
	}
	return a, errors.Join(r.errs...)
}

// publicURL reads BENCHWATCH_PUBLIC_URL, the origin of the API as users
// open it: http(s)://host[:port], without a path. A final / is dropped.
func (r *reader) publicURL(def string) string {
	v := strings.TrimSuffix(r.str("BENCHWATCH_PUBLIC_URL", def), "/")
	if v == "" {
		return ""
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		r.bad("BENCHWATCH_PUBLIC_URL", "must be like https://bench.example.com, without a path, not %q", v)
	}
	return v
}

// SecureCookies reports whether cookies must only travel over HTTPS: they
// do as soon as the public URL is an https URL.
func (a API) SecureCookies() bool {
	return strings.HasPrefix(a.PublicURL, "https://")
}

func (r *reader) float(name string, def, lo, hi float64) float64 {
	v := r.getenv(name)
	if v == "" {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || !(f >= lo && f <= hi) {
		r.bad(name, "must be a number between %v and %v, not %q", lo, hi, v)
		return def
	}
	return f
}

func (r *reader) boolean(name string, def bool) bool {
	v := r.getenv(name)
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.bad(name, "must be true or false, not %q", v)
		return def
	}
	return b
}

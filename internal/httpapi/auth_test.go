package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/malo-42/benchwatch/internal/github"
)

func TestLocalPath(t *testing.T) {
	for next, want := range map[string]string{
		"":                              "/",
		"/":                             "/",
		"/repos/3":                      "/repos/3",
		"/runs/12?tab=why#top":          "/runs/12?tab=why#top",
		"repos/3":                       "/",
		"//evil.example":                "/",
		`/\evil.example`:                "/",
		"https://evil.example/":         "/",
		"javascript:alert(1)":           "/",
		"/%zz":                          "/",
		"/" + strings.Repeat("a", 1024): "/",
	} {
		if got := localPath(next); got != want {
			t.Errorf("localPath(%q) = %q, want %q", next, got, want)
		}
	}
}

// fakeGitHub answers the calls of a sign-in like GitHub: the token
// endpoint, the user and the repositories of its installations.
type fakeGitHub struct {
	*httptest.Server
	t        *testing.T
	mu       sync.Mutex
	verifier string // the code_verifier of the last exchange
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	g := &fakeGitHub{t: t}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" || r.FormValue("client_id") != "Iv23test" || r.FormValue("client_secret") != "client secret" ||
			r.FormValue("redirect_uri") != "https://bench.example/auth/callback" {
			t.Errorf("exchange: %s %v", r.Header, r.Form)
		}
		g.mu.Lock()
		g.verifier = r.FormValue("code_verifier")
		g.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.FormValue("code") {
		case "good":
			_, _ = io.WriteString(w, `{"access_token": "ghu_user", "token_type": "bearer", "scope": ""}`)
		case "used":
			_, _ = io.WriteString(w, `{"error": "bad_verification_code", "error_description": "The code passed is incorrect or expired."}`)
		default:
			http.Error(w, `{"message": "boom"}`, http.StatusInternalServerError)
		}
	})
	user := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer ghu_user" {
				http.Error(w, `{"message": "Bad credentials"}`, http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			h(w, r)
		}
	}
	mux.HandleFunc("GET /user", user(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"id": 1, "login": "alice", "name": "Alice Liddell", "avatar_url": "https://avatars.example/1b"}`)
	}))
	mux.HandleFunc("GET /user/installations", user(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"total_count": 2, "installations": [{"id": 9}, {"id": 10}]}`)
	}))
	mux.HandleFunc("GET /user/installations/9/repositories", user(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"total_count": 3, "repositories": [
			{"id": 101, "full_name": "acme/Parser", "permissions": {"admin": false, "maintain": true, "push": true, "triage": true, "pull": true}},
			{"id": 102, "full_name": "acme/encoder", "permissions": {"admin": false, "maintain": false, "push": false, "triage": false, "pull": true}},
			{"id": 103, "full_name": "Acme/alpha", "permissions": {"admin": false, "maintain": false, "push": false, "triage": false, "pull": false}}]}`)
	}))
	mux.HandleFunc("GET /user/installations/10/repositories", user(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"total_count": 2, "repositories": [
			{"id": 104, "full_name": "zed/hidden", "permissions": {"admin": true, "maintain": true, "push": true, "triage": true, "pull": true}},
			{"id": 900, "full_name": "zed/unknown", "permissions": {"admin": true, "maintain": true, "push": true, "triage": true, "pull": true}}]}`)
	}))
	g.Server = httptest.NewServer(mux)
	t.Cleanup(g.Close)
	return g
}

func (g *fakeGitHub) oauth() *github.OAuth {
	return &github.OAuth{
		ClientID: "Iv23test", ClientSecret: "client secret", RedirectURL: "https://bench.example/auth/callback",
		WebURL: g.URL, APIURL: g.URL, HTTP: g.Client(),
	}
}

// signIn starts a sign-in and returns the cookie of the sign-in and the
// query of the authorization URL.
func signIn(t *testing.T, h http.Handler, next string) (*http.Cookie, url.Values) {
	t.Helper()
	w := do(t, h, "GET", "/auth/login?next="+url.QueryEscape(next), nil)
	if w.Code != http.StatusFound {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	loc, err := url.Parse(w.Header().Get("Location"))
	if err != nil || loc.Path != "/login/oauth/authorize" {
		t.Fatalf("Location %q", w.Header().Get("Location"))
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Name != oauthCookie {
		t.Fatalf("cookies %+v", cookies)
	}
	c := cookies[0]
	if c.Path != "/auth/" || c.MaxAge != 600 || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie %+v", c)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control %q", cc)
	}
	return c, loc.Query()
}

// callback comes back from GitHub with the cookie c.
func callback(t *testing.T, h http.Handler, c *http.Cookie, query string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), "GET", "/auth/callback?"+query, nil)
	if c != nil {
		r.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestSignIn(t *testing.T) {
	f := newFixture(t)
	g := newFakeGitHub(t)
	cfg := testConfig()
	cfg.SecureCookies, cfg.OAuth = true, g.oauth()
	log, logs := testLogger()
	h := New(f.st, cfg, log).Handler()

	c, q := signIn(t, h, "/repos/3?tab=history")
	if !c.Secure {
		t.Error("the sign-in cookie is not Secure")
	}
	if q.Get("client_id") != "Iv23test" || q.Get("redirect_uri") != "https://bench.example/auth/callback" || q.Get("code_challenge_method") != "S256" ||
		q.Get("state") == "" || q.Get("allow_signup") != "false" {
		t.Errorf("authorize query %v", q)
	}
	w := callback(t, h, c, "code=good&state="+url.QueryEscape(q.Get("state")))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/repos/3?tab=history" {
		t.Fatalf("callback: %d %s %s", w.Code, w.Header(), w.Body)
	}
	if got := github.Challenge(g.verifier); got != q.Get("code_challenge") {
		t.Errorf("the verifier sent to GitHub does not match the challenge")
	}
	var session *http.Cookie
	for _, c := range w.Result().Cookies() {
		switch c.Name {
		case oauthCookie:
			if c.MaxAge >= 0 {
				t.Errorf("the sign-in cookie is kept: %+v", c)
			}
		case SessionCookie:
			session = c
		}
	}
	if session == nil {
		t.Fatalf("no session cookie: %s", w.Header())
	}
	if !strings.Contains(logs.String(), `msg="signed in"`) || !strings.Contains(logs.String(), "login=alice repositories=5") {
		t.Errorf("logs:\n%s", logs)
	}

	me := ok[User](t, f.call(session.Value, "GET", "/api/me", "", ""), http.StatusOK, "User")
	if me.Login != "alice" || me.Name != "Alice Liddell" || me.AvatarURL != "https://avatars.example/1b" {
		t.Errorf("me %+v", me)
	}
	// The access of alice is now her roles on GitHub: write on parser
	// (maintain), read on encoder, nothing on alpha, admin on hidden.
	page := ok[Page[Repo]](t, f.call(session.Value, "GET", "/api/repos", "", ""), http.StatusOK, "RepoPage")
	got := make(map[string]string)
	for _, r := range page.Items {
		got[r.FullName] = r.Permission
	}
	want := map[string]string{"acme/Parser": PermissionWrite, "acme/encoder": PermissionRead, "zed/hidden": PermissionAdmin}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("access %v, want %v", got, want)
	}

	// The cookie of a finished sign-in cannot be used again.
	errorOf(t, callback(t, h, nil, "code=good&state="+url.QueryEscape(q.Get("state"))), http.StatusBadRequest, CodeBadRequest)
}

func TestSignInErrors(t *testing.T) {
	f := newFixture(t)
	g := newFakeGitHub(t)
	cfg := testConfig()
	cfg.OAuth = g.oauth()
	log, logs := testLogger()
	h := New(f.st, cfg, log).Handler()

	c, q := signIn(t, h, "//evil.example")
	state := url.QueryEscape(q.Get("state"))
	for _, tc := range []struct {
		name   string
		cookie *http.Cookie
		query  string
		status int
		code   string
	}{
		{"no cookie", nil, "code=good&state=" + state, http.StatusBadRequest, CodeBadRequest},
		{"forged cookie", &http.Cookie{Name: oauthCookie, Value: "forged"}, "code=good&state=forged", http.StatusBadRequest, CodeBadRequest},
		{"other state", c, "code=good&state=OTHER", http.StatusBadRequest, CodeBadRequest},
		{"no code", c, "state=" + state, http.StatusBadRequest, CodeBadRequest},
		{"refused by the user", c, "error=access_denied&state=" + state, http.StatusUnauthorized, CodeUnauthorized},
		{"code already used", c, "code=used&state=" + state, http.StatusUnauthorized, CodeUnauthorized},
		{"GitHub fails", c, "code=boom&state=" + state, http.StatusBadGateway, CodeBadGateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			errorOf(t, callback(t, h, tc.cookie, tc.query), tc.status, tc.code)
		})
	}
	if !strings.Contains(logs.String(), `msg="GitHub failed"`) {
		t.Errorf("logs:\n%s", logs)
	}

	// Another site is never the next page.
	w := callback(t, h, c, "code=good&state="+state)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Errorf("callback: %d %s", w.Code, w.Header())
	}

	// Without the App, signing in is not available.
	log, _ = testLogger()
	h = New(f.st, testConfig(), log).Handler()
	errorOf(t, do(t, h, "GET", "/auth/login", nil), http.StatusServiceUnavailable, CodeUnavailable)
	errorOf(t, callback(t, h, c, "code=good&state="+state), http.StatusServiceUnavailable, CodeUnavailable)
}

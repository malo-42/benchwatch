package github

import (
	"encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestChallenge(t *testing.T) {
	// The example of RFC 7636, appendix B.
	if got := Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Errorf("Challenge = %s", got)
	}
	v := NewVerifier()
	if len(v) != 52 || v == NewVerifier() {
		t.Errorf("NewVerifier = %q", v)
	}
}

func TestAuthCodeURL(t *testing.T) {
	o := &OAuth{ClientID: "Iv23liTest", RedirectURL: "https://bench.example.com/auth/callback"}
	u, err := url.Parse(o.AuthCodeURL("STATE", "VERIFIER"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme+"://"+u.Host+u.Path != "https://github.com/login/oauth/authorize" {
		t.Errorf("URL = %s", u)
	}
	want := url.Values{
		"client_id": {"Iv23liTest"}, "redirect_uri": {"https://bench.example.com/auth/callback"}, "state": {"STATE"},
		"code_challenge": {Challenge("VERIFIER")}, "code_challenge_method": {"S256"}, "allow_signup": {"false"},
	}
	if u.Query().Encode() != want.Encode() {
		t.Errorf("query = %s\nwant    %s", u.Query().Encode(), want.Encode())
	}
}

// fakeSignIn serves the token endpoint of github.com and the user
// endpoints of the API: user "malo" (ID 77) has two installations, the
// first one with 101 repositories.
func fakeSignIn(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /login/oauth/access_token", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept") != "application/json" {
			t.Errorf("Accept = %q", r.Header.Get("Accept"))
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		f := r.PostForm
		switch {
		case f.Get("client_id") != "Iv23liTest" || f.Get("client_secret") != "s3cret" || f.Get("redirect_uri") != "https://b.example/auth/callback":
			http.Error(w, `{"error": "incorrect_client_credentials"}`, http.StatusUnauthorized)
		case f.Get("code") != "good" || f.Get("code_verifier") != "VERIFIER":
			_, _ = fmt.Fprint(w, `{"error": "bad_verification_code", "error_description": "The code passed is incorrect or expired."}`)
		default:
			_, _ = fmt.Fprint(w, `{"access_token": "ghu_user", "expires_in": 28800, "refresh_token": "ghr_x", "token_type": "bearer", "scope": ""}`)
		}
	})
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer ghu_user" {
				http.Error(w, `{"message": "Bad credentials"}`, http.StatusUnauthorized)
				return
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /user", auth(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `{"login": "malo", "id": 77, "name": null, "avatar_url": "https://avatars.example/77", "type": "User"}`)
	}))
	mux.HandleFunc("GET /user/installations", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") != "1" {
			_, _ = fmt.Fprint(w, `{"total_count": 2, "installations": []}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"total_count": 2, "installations": [{"id": 1, "account": {"login": "acme"}}, {"id": 2, "account": {"login": "malo"}}]}`)
	}))
	mux.HandleFunc("GET /user/installations/{id}/repositories", auth(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		var repos []map[string]any
		switch r.PathValue("id") {
		case "1":
			for i := (page - 1) * 100; i < min(page*100, 101); i++ {
				repos = append(repos, map[string]any{
					"id": 1000 + i, "name": fmt.Sprint("r", i), "full_name": fmt.Sprint("acme/r", i),
					"permissions": map[string]bool{"admin": false, "maintain": false, "push": false, "triage": false, "pull": true},
				})
			}
		case "2":
			repos = append(repos, map[string]any{
				"id": 5, "name": "benchwatch", "full_name": "malo/benchwatch", "owner": map[string]any{"login": "malo"},
				"permissions": map[string]bool{"admin": true, "maintain": true, "push": true, "triage": true, "pull": true},
			})
		}
		_ = json.MarshalWrite(w, map[string]any{"total_count": len(repos), "repositories": repos})
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestExchange(t *testing.T) {
	srv := fakeSignIn(t)
	o := &OAuth{ClientID: "Iv23liTest", ClientSecret: "s3cret", RedirectURL: "https://b.example/auth/callback", WebURL: srv.URL, APIURL: srv.URL, HTTP: srv.Client()}
	tok, err := o.Exchange(t.Context(), "good", "VERIFIER")
	if err != nil || tok != "ghu_user" {
		t.Fatalf("token %q, err %v", tok, err)
	}
	_, err = o.Exchange(t.Context(), "expired", "VERIFIER")
	if !errors.Is(err, ErrOAuth) || !strings.Contains(err.Error(), "bad_verification_code") {
		t.Errorf("bad code: err = %v, want ErrOAuth", err)
	}
	o.ClientSecret = "wrong"
	if _, err := o.Exchange(t.Context(), "good", "VERIFIER"); !errors.Is(err, ErrAPI) {
		t.Errorf("bad secret: err = %v, want ErrAPI", err)
	}
}

func TestUserAndRepositories(t *testing.T) {
	srv := fakeSignIn(t)
	o := &OAuth{APIURL: srv.URL, HTTP: srv.Client()}
	c := o.UserClient("ghu_user")
	u, err := c.User(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if u != (User{ID: 77, Login: "malo", AvatarURL: "https://avatars.example/77"}) {
		t.Errorf("user = %+v", u)
	}
	repos, err := c.UserRepositories(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 102 {
		t.Fatalf("%d repositories, want 102", len(repos))
	}
	first, last := repos[0], repos[101]
	if first.ID != 1000 || first.InstallationID != 1 || first.Permissions.Level() != PermissionRead {
		t.Errorf("first = %+v", first)
	}
	if owner, name := last.OwnerName(); last.ID != 5 || last.InstallationID != 2 || owner+"/"+name != "malo/benchwatch" ||
		last.Permissions.Level() != PermissionAdmin {
		t.Errorf("last = %+v", last)
	}
	if _, err := o.UserClient("expired").UserRepositories(t.Context()); !errors.Is(err, ErrAPI) {
		t.Errorf("bad token: err = %v", err)
	}
}

func TestLevel(t *testing.T) {
	for _, tc := range []struct {
		p    RepositoryPermissions
		want string
	}{
		{RepositoryPermissions{Admin: true}, PermissionAdmin},
		{RepositoryPermissions{Maintain: true, Pull: true}, PermissionWrite},
		{RepositoryPermissions{Push: true}, PermissionWrite},
		{RepositoryPermissions{Triage: true}, PermissionRead},
		{RepositoryPermissions{Pull: true}, PermissionRead},
		{RepositoryPermissions{}, PermissionNone},
	} {
		if got := tc.p.Level(); got != tc.want {
			t.Errorf("%+v: Level = %s, want %s", tc.p, got, tc.want)
		}
	}
}

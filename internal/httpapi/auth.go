package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/store"
)

const (
	// oauthCookie keeps the state of a sign-in, from /auth/login to
	// /auth/callback.
	oauthCookie = "bw_oauth"
	// signInTime is how long a user has to authorize the App on GitHub.
	signInTime = 10 * time.Minute
	// signInTimeout bounds the calls to GitHub of the callback.
	signInTimeout = 20 * time.Second
)

// login starts the sign-in with GitHub: it keeps a random state, a PKCE
// verifier and the page to come back to (the next parameter, a path of
// this site) in a short-lived cookie, then sends the browser to GitHub.
func (s *Server) login(w http.ResponseWriter, r *http.Request) error {
	if s.cfg.OAuth == nil {
		return errorf(http.StatusServiceUnavailable, CodeUnavailable, "sign-in with GitHub is not configured on this server")
	}
	state, verifier := rand.Text(), github.NewVerifier()
	next := localPath(r.URL.Query().Get("next"))
	http.SetCookie(w, s.oauthCookie(state+"."+verifier+"."+base64.RawURLEncoding.EncodeToString([]byte(next)), signInTime))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, s.cfg.OAuth.AuthCodeURL(state, verifier), http.StatusFound)
	return nil
}

// oauthCookie returns the cookie of a sign-in, valid for maxAge; 0 deletes
// it. It is only sent to /auth/, and SameSite=Lax lets GitHub's redirect
// to the callback bring it.
func (s *Server) oauthCookie(value string, maxAge time.Duration) *http.Cookie {
	c := &http.Cookie{
		Name: oauthCookie, Value: value, Path: "/auth/", MaxAge: int(maxAge.Seconds()),
		HttpOnly: true, Secure: s.cfg.SecureCookies, SameSite: http.SameSiteLaxMode,
	}
	if maxAge == 0 {
		c.MaxAge = -1
	}
	return c
}

// localPath returns next if it is a path of this site, and / otherwise: a
// sign-in never sends the user to another site.
func localPath(next string) string {
	u, err := url.Parse(next)
	if err != nil || next == "" || len(next) > 1024 || !strings.HasPrefix(next, "/") ||
		strings.HasPrefix(next, "//") || strings.Contains(next, `\`) || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return next
}

// callback ends the sign-in: GitHub sends the browser back with a code and
// the state. The code becomes a user access token, which reads the user and
// the repositories they can reach through the App, with their roles. The
// access of the user is replaced by these roles, a session starts, and the
// token is forgotten.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) error {
	if s.cfg.OAuth == nil {
		return errorf(http.StatusServiceUnavailable, CodeUnavailable, "sign-in with GitHub is not configured on this server")
	}
	c, err := r.Cookie(oauthCookie)
	parts := []string{}
	if err == nil {
		parts = strings.Split(c.Value, ".")
	}
	http.SetCookie(w, s.oauthCookie("", 0)) // a state is used once
	w.Header().Set("Cache-Control", "no-store")
	if len(parts) != 3 {
		return badRequest("the sign-in expired or started in another browser: start again at /auth/login")
	}
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		return errorf(http.StatusUnauthorized, CodeUnauthorized, "GitHub did not sign you in: %s", e)
	}
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(parts[0])) != 1 || q.Get("code") == "" {
		return badRequest("the sign-in does not match the one this browser started: start again at /auth/login")
	}
	next := "/"
	if raw, err := base64.RawURLEncoding.DecodeString(parts[2]); err == nil {
		next = localPath(string(raw))
	}

	ctx, cancel := context.WithTimeout(r.Context(), signInTimeout)
	defer cancel()
	token, err := s.cfg.OAuth.Exchange(ctx, q.Get("code"), parts[1])
	if errors.Is(err, github.ErrOAuth) {
		return errorf(http.StatusUnauthorized, CodeUnauthorized, "GitHub refused the sign-in, start again at /auth/login")
	}
	if err != nil {
		return s.badGateway(r, err)
	}
	gh := s.cfg.OAuth.UserClient(token)
	ghUser, err := gh.User(ctx)
	if err != nil {
		return s.badGateway(r, err)
	}
	repos, err := gh.UserRepositories(ctx)
	if err != nil {
		return s.badGateway(r, err)
	}
	u, err := s.saveSignIn(ctx, ghUser, repos)
	if err != nil {
		return err
	}
	if err := s.StartSession(ctx, w, u.ID); err != nil {
		return err
	}
	s.log.InfoContext(r.Context(), "signed in", "user", u.ID, "login", u.Login, "repositories", len(repos))
	http.Redirect(w, r, next, http.StatusSeeOther)
	return nil
}

// saveSignIn records the user and replaces their access with their roles
// on the repositories that benchwatch knows, in one transaction.
func (s *Server) saveSignIn(ctx context.Context, ghUser github.User, repos []github.UserRepository) (store.User, error) {
	return store.InTx(ctx, s.store, func(q *store.Queries) (store.User, error) {
		u, err := q.UpsertUser(ctx, store.UpsertUserParams{GitHubID: ghUser.ID, Login: ghUser.Login, Name: ghUser.Name, AvatarURL: ghUser.AvatarURL})
		if err != nil {
			return u, err
		}
		if _, err := q.DeleteUserAccess(ctx, u.ID); err != nil {
			return u, err
		}
		levels := make(map[int64]string, len(repos))
		ids := make([]int64, 0, len(repos))
		for _, r := range repos {
			levels[r.ID] = r.Permissions.Level()
			ids = append(ids, r.ID)
		}
		known, err := q.ListRepositoriesByGitHubIDs(ctx, ids)
		if err != nil {
			return u, err
		}
		for _, repo := range known {
			level := levels[repo.GitHubID]
			if level == github.PermissionNone {
				continue
			}
			if err := q.SetRepositoryAccess(ctx, store.SetRepositoryAccessParams{UserID: u.ID, RepositoryID: repo.ID, Permission: level}); err != nil {
				return u, err
			}
		}
		return u, nil
	})
}

// badGateway logs an error of GitHub and reports it as a 502.
func (s *Server) badGateway(r *http.Request, err error) error {
	s.log.WarnContext(r.Context(), "GitHub failed", "err", err, "request_id", requestID(r.Context()))
	return errorf(http.StatusBadGateway, CodeBadGateway, "GitHub did not answer as expected, try again later")
}

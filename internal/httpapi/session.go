package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"time"

	"github.com/malo-42/benchwatch/internal/store"
)

// SessionCookie is the name of the session cookie.
const SessionCookie = "bw_session"

// NewSessionToken returns a new random session token, for the cookie, and
// its hash, for the database.
func NewSessionToken() (token string, hash []byte) {
	token = rand.Text() + rand.Text() // 2 × 128 bits of randomness
	return token, hashToken(token)
}

func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// StartSession opens a session for the user and sets its cookie on w.
func (s *Server) StartSession(ctx context.Context, w http.ResponseWriter, userID int64) error {
	token, hash := NewSessionToken()
	expires := time.Now().Add(s.cfg.SessionTTL)
	if err := s.store.CreateSession(ctx, store.CreateSessionParams{TokenHash: hash, UserID: userID, ExpiresAt: expires}); err != nil {
		return err
	}
	http.SetCookie(w, s.cookie(token, expires))
	return nil
}

// cookie returns the session cookie: HttpOnly so that scripts cannot read
// it, SameSite=Lax so that other sites cannot send it with their forms, and
// Secure when the API is served over HTTPS.
func (s *Server) cookie(token string, expires time.Time) *http.Cookie {
	c := &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		HttpOnly: true, Secure: s.cfg.SecureCookies, SameSite: http.SameSiteLaxMode,
	}
	if expires.IsZero() {
		c.MaxAge = -1 // delete it
	} else {
		c.Expires = expires
	}
	return c
}

// user returns the signed-in user of the request; authenticate guarantees
// that there is one.
func user(ctx context.Context) store.User {
	u, _ := ctx.Value(keyUser).(store.User)
	return u
}

// authenticate lets through the requests that carry a valid session cookie,
// with their user in the context, and answers 401 to the others.
func (s *Server) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil || c.Value == "" || len(c.Value) > 256 {
			writeError(w, r, s.log, errorf(http.StatusUnauthorized, CodeUnauthorized, "sign in first"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), s.cfg.RequestTimeout) // an event stream has no other
		row, err := s.store.GetSessionUser(ctx, hashToken(c.Value))
		cancel()
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, r, s.log, errorf(http.StatusUnauthorized, CodeUnauthorized, "the session has expired, sign in again"))
			return
		}
		if err != nil {
			writeError(w, r, s.log, err)
			return
		}
		if in, ok := r.Context().Value(keyInfo).(*info); ok {
			in.userID = row.User.ID
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyUser, row.User)))
	})
}

// CleanSessions deletes the expired sessions every hour until ctx ends.
func (s *Server) CleanSessions(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		n, err := s.store.DeleteExpiredSessions(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			s.log.Warn("expired sessions not deleted", "err", err)
		case n > 0:
			s.log.Info("expired sessions deleted", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

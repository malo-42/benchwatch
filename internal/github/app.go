package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ErrPrivateKey is returned by ParsePrivateKey for anything but an RSA
// private key in PEM.
var ErrPrivateKey = errors.New("github: invalid private key")

const (
	// jwtBackdate puts the issue date of a JWT in the past, in case the
	// clock of GitHub is a little behind ours.
	jwtBackdate = 60 * time.Second
	// jwtLifetime keeps a JWT under the 10 minutes that GitHub accepts.
	jwtLifetime = 9 * time.Minute
	// tokenMargin is how long before it expires a cached token is replaced:
	// a token handed out must last for the calls that follow.
	tokenMargin = 5 * time.Minute
)

// ParsePrivateKey reads the private key of a GitHub App: the PEM file that
// GitHub generates ("RSA PRIVATE KEY", PKCS #1), or the same key in PKCS #8
// ("PRIVATE KEY").
func ParsePrivateKey(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("%w: no PEM block", ErrPrivateKey)
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPrivateKey, err)
		}
		return key, nil
	case "PRIVATE KEY":
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPrivateKey, err)
		}
		rsaKey, ok := key.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%w: %T is not an RSA key", ErrPrivateKey, key)
		}
		return rsaKey, nil
	default:
		return nil, fmt.Errorf("%w: unexpected PEM block %q", ErrPrivateKey, block.Type)
	}
}

// App authenticates as a GitHub App. It signs JSON Web Tokens with the
// private key of the App, and exchanges them for installation tokens, which
// act on the repositories of one installation. Set the exported fields
// before the first call; an App is then safe for concurrent use.
type App struct {
	ClientID string           // client ID of the App (Iv23…), the issuer of its JWTs
	Key      *rsa.PrivateKey  // from ParsePrivateKey
	BaseURL  string           // DefaultBaseURL if empty
	HTTP     *http.Client     // nil means http.DefaultClient
	Now      func() time.Time // nil means time.Now; tests move the clock

	mu     sync.Mutex
	tokens map[int64]Token // cached installation tokens, by installation
}

func (a *App) now() time.Time {
	if a.Now == nil {
		return time.Now()
	}
	return a.Now()
}

// JWT returns a JSON Web Token that authenticates the App itself, signed
// with RS256: issued 60 seconds ago, valid for 9 minutes, issued by the
// client ID.
func (a *App) JWT() (string, error) {
	if a.Key == nil || a.ClientID == "" {
		return "", errors.New("github: the App needs a client ID and a private key")
	}
	now := a.now()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"}, json.Deterministic(true))
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		IssuedAt  int64  `json:"iat"`
		ExpiresAt int64  `json:"exp"`
		Issuer    string `json:"iss"`
	}{now.Add(-jwtBackdate).Unix(), now.Add(jwtLifetime).Unix(), a.ClientID})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signed := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signed))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.Key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("github: sign the JWT: %w", err)
	}
	return signed + "." + enc.EncodeToString(sig), nil
}

// Token is an installation access token.
type Token struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// TokenOptions narrows an installation token. The zero value asks for
// every repository and every permission of the installation.
type TokenOptions struct {
	RepositoryIDs []int64           `json:"repository_ids,omitempty"` // GitHub IDs of the repositories
	Permissions   map[string]string `json:"permissions,omitempty"`    // for example {"contents": "read"}
}

// InstallationToken creates a token for the installation with POST
// /app/installations/{id}/access_tokens (201). GitHub makes it expire
// after one hour.
func (a *App) InstallationToken(ctx context.Context, installationID int64, opts TokenOptions) (Token, error) {
	jwt, err := a.JWT()
	if err != nil {
		return Token{}, err
	}
	c := &Client{BaseURL: a.BaseURL, Token: jwt, HTTP: a.HTTP}
	var tok Token
	path := fmt.Sprintf("/app/installations/%d/access_tokens", installationID)
	if err := c.do(ctx, http.MethodPost, path, opts, http.StatusCreated, &tok); err != nil {
		return Token{}, err
	}
	if tok.Token == "" {
		return Token{}, fmt.Errorf("github: POST %s: the response has no token", path)
	}
	return tok, nil
}

// Installation returns a client that acts as the App on the repositories
// of the installation. Its token is cached, and replaced 5 minutes before
// it expires.
func (a *App) Installation(ctx context.Context, installationID int64) (*Client, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	tok, ok := a.tokens[installationID]
	if !ok || a.now().Add(tokenMargin).After(tok.ExpiresAt) {
		var err error
		if tok, err = a.InstallationToken(ctx, installationID, TokenOptions{}); err != nil {
			return nil, err
		}
		if a.tokens == nil {
			a.tokens = make(map[int64]Token)
		}
		a.tokens[installationID] = tok
	}
	return &Client{BaseURL: a.BaseURL, Token: tok.Token, HTTP: a.HTTP}, nil
}

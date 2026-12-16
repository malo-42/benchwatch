package github

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// DefaultWebURL is the site where users sign in.
const DefaultWebURL = "https://github.com"

// ErrOAuth is returned when GitHub refuses to give a user access token.
var ErrOAuth = errors.New("github: sign-in refused")

// OAuth signs users in with the web application flow of a GitHub App,
// protected by PKCE: the user authorizes the App on GitHub, which sends
// them back to RedirectURL with a code; Exchange trades the code for a
// user access token.
type OAuth struct {
	ClientID     string       // client ID of the App
	ClientSecret string       // a client secret of the App
	RedirectURL  string       // the callback URL, registered in the settings of the App
	WebURL       string       // DefaultWebURL if empty
	APIURL       string       // DefaultBaseURL if empty
	HTTP         *http.Client // nil means http.DefaultClient
}

// NewVerifier returns a new PKCE code verifier: 52 random characters
// (2 × 128 bits).
func NewVerifier() string {
	return rand.Text() + rand.Text()
}

// Challenge returns the S256 code challenge of a verifier: its SHA-256, in
// unpadded base64url.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (o *OAuth) webURL() string {
	if o.WebURL == "" {
		return DefaultWebURL
	}
	return strings.TrimSuffix(o.WebURL, "/")
}

// AuthCodeURL returns the page of GitHub where the user authorizes the App.
// state comes back unchanged with the code: it ties the callback to the
// browser that started the sign-in. verifier stays secret until Exchange.
func (o *OAuth) AuthCodeURL(state, verifier string) string {
	q := url.Values{
		"client_id":             {o.ClientID},
		"redirect_uri":          {o.RedirectURL},
		"state":                 {state},
		"code_challenge":        {Challenge(verifier)},
		"code_challenge_method": {"S256"},
		"allow_signup":          {"false"},
	}
	return o.webURL() + "/login/oauth/authorize?" + q.Encode()
}

// Exchange trades the code of the callback for a user access token, with
// POST /login/oauth/access_token. GitHub reports a refused code with an
// error field, even with the status 200: it gives an error wrapping
// ErrOAuth.
func (o *OAuth) Exchange(ctx context.Context, code, verifier string) (string, error) {
	form := url.Values{
		"client_id":     {o.ClientID},
		"client_secret": {o.ClientSecret},
		"code":          {code},
		"redirect_uri":  {o.RedirectURL},
		"code_verifier": {verifier},
	}
	endpoint := o.webURL() + "/login/oauth/access_token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	client := (&Client{HTTP: o.HTTP}).client()
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", &APIError{Method: http.MethodPost, Route: "/login/oauth/access_token", Status: resp.StatusCode, Body: string(bytes.TrimSpace(body[:min(len(body), maxErrorBody)]))}
	}
	var out struct {
		AccessToken string `json:"access_token"`
		Error       string `json:"error"`
		Description string `json:"error_description"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("github: decode the access token: %w", err)
	}
	if out.Error != "" {
		return "", fmt.Errorf("%w: %s: %s", ErrOAuth, out.Error, out.Description)
	}
	if out.AccessToken == "" {
		return "", fmt.Errorf("%w: no access token in the answer", ErrOAuth)
	}
	return out.AccessToken, nil
}

// UserClient returns a client that acts as the user of the token.
func (o *OAuth) UserClient(token string) *Client {
	return &Client{BaseURL: o.APIURL, Token: token, HTTP: o.HTTP}
}

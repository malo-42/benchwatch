package github

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	// DefaultBaseURL is the URL of the public GitHub API.
	DefaultBaseURL = "https://api.github.com"
	// APIVersion is sent in the X-GitHub-Api-Version header.
	APIVersion = "2026-03-10"
	// maxErrorBody is the number of response bytes kept in an APIError.
	maxErrorBody = 512
)

// ErrAPI is matched by every APIError: the API answered with an unexpected
// status.
var ErrAPI = errors.New("github: unexpected API response")

// APIError is returned when the API answers with an unexpected status. Its
// message reads "github: unexpected API response: GET /repos/…: 403 <body>".
type APIError struct {
	Method string // HTTP method of the request
	Route  string // path of the request, without its query
	Status int    // status of the response
	Body   string // the start of the response body
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%v: %s %s: %d %s", ErrAPI, e.Method, e.Route, e.Status, e.Body)
}

// Is makes errors.Is(err, ErrAPI) true for an APIError.
func (e *APIError) Is(target error) bool { return target == ErrAPI }

// Client talks to the GitHub REST API. There is no constructor: a struct
// literal is enough.
type Client struct {
	BaseURL string       // DefaultBaseURL, or the URL of an httptest.Server
	Token   string       // sent as "Authorization: Bearer <Token>"
	HTTP    *http.Client // nil means http.DefaultClient
}

// do sends one request with an optional JSON body, checks the status and
// decodes the JSON response into out, unless out is nil.
func (c *Client) do(ctx context.Context, method, path string, in any, want int, out any) error {
	var body io.Reader
	if in != nil {
		data, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(data)
	}
	base := c.BaseURL
	if base == "" {
		base = DefaultBaseURL
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(base, "/")+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", APIVersion)
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	route, _, _ := strings.Cut(path, "?")
	if resp.StatusCode != want {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return &APIError{Method: method, Route: route, Status: resp.StatusCode, Body: string(bytes.TrimSpace(msg))}
	}
	if out == nil {
		return nil
	}
	if err := json.UnmarshalRead(resp.Body, out); err != nil {
		return fmt.Errorf("github: %s %s: decode response: %w", method, route, err)
	}
	return nil
}

func (c *Client) client() *http.Client {
	if c.HTTP == nil {
		return http.DefaultClient
	}
	return c.HTTP
}

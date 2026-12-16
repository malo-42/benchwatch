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
	// Marker is the first line of every benchwatch comment: invisible once
	// rendered, it makes the comment easy to find again.
	Marker = "<!-- benchwatch -->"
	// perPage is the page size used to list comments (the API maximum).
	perPage = 100
	// maxErrorBody is the number of response bytes kept in an ErrAPI error.
	maxErrorBody = 512
)

// ErrAPI is returned when the API answers with an unexpected status. It is
// wrapped: "github: unexpected API response: GET /repos/…: 403 <body>".
var ErrAPI = errors.New("github: unexpected API response")

// Client talks to the GitHub REST API. There is no constructor: a struct
// literal is enough.
type Client struct {
	BaseURL string       // DefaultBaseURL, or the URL of an httptest.Server
	Token   string       // sent as "Authorization: Bearer <Token>"
	HTTP    *http.Client // nil means http.DefaultClient
}

// Comment is a comment on a pull request.
type Comment struct {
	ID      int64  `json:"id"`       // identifier, for PATCH
	Body    string `json:"body"`     // Markdown text
	HTMLURL string `json:"html_url"` // link to the comment
}

// UpsertComment publishes body, preceded by Marker and a newline, on the
// pull request pr of the repository repo ("owner/name"). It walks the pages
// of GET /repos/{repo}/issues/{pr}/comments?per_page=100&page=N (200
// expected); the first comment whose body starts with Marker is replaced
// with PATCH /repos/{repo}/issues/comments/{id} (200). Otherwise: POST
// /repos/{repo}/issues/{pr}/comments (201). Every request sends Accept:
// application/vnd.github+json, X-GitHub-Api-Version and Authorization.
func (c *Client) UpsertComment(ctx context.Context, repo string, pr int, body string) (Comment, error) {
	payload := map[string]string{"body": Marker + "\n" + body}
	for page := 1; ; page++ {
		var comments []Comment
		path := fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=%d&page=%d", repo, pr, perPage, page)
		if err := c.do(ctx, http.MethodGet, path, nil, http.StatusOK, &comments); err != nil {
			return Comment{}, err
		}
		for _, existing := range comments {
			if strings.HasPrefix(existing.Body, Marker) {
				var updated Comment
				path := fmt.Sprintf("/repos/%s/issues/comments/%d", repo, existing.ID)
				err := c.do(ctx, http.MethodPatch, path, payload, http.StatusOK, &updated)
				return updated, err
			}
		}
		if len(comments) < perPage {
			break
		}
	}
	var created Comment
	path := fmt.Sprintf("/repos/%s/issues/%d/comments", repo, pr)
	err := c.do(ctx, http.MethodPost, path, payload, http.StatusCreated, &created)
	return created, err
}

// do sends one request with an optional JSON body, checks the status and
// decodes the JSON response into out.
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

	client := c.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != want {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		route, _, _ := strings.Cut(path, "?")
		return fmt.Errorf("%w: %s %s: %d %s", ErrAPI, method, route, resp.StatusCode, bytes.TrimSpace(msg))
	}
	if err := json.UnmarshalRead(resp.Body, out); err != nil {
		return fmt.Errorf("github: %s %s: decode response: %w", method, path, err)
	}
	return nil
}

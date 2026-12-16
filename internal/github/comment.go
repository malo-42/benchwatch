package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

const (
	// Marker is the first line of every benchwatch comment: invisible once
	// rendered, it makes the comment easy to find again.
	Marker = "<!-- benchwatch -->"
	// perPage is the page size used to list comments (the API maximum).
	perPage = 100
)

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

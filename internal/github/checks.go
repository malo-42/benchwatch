package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// Statuses and conclusions of a check run.
const (
	CheckQueued     = "queued"
	CheckInProgress = "in_progress"
	CheckCompleted  = "completed"

	ConclusionSuccess   = "success"
	ConclusionFailure   = "failure"
	ConclusionNeutral   = "neutral"
	ConclusionCancelled = "cancelled"
)

// MaxCheckText is the maximum length of the summary and of the text of a
// check run.
const MaxCheckText = 65535

// CheckOutput is what a check run shows on GitHub.
type CheckOutput struct {
	Title   string `json:"title"`
	Summary string `json:"summary"`        // Markdown, at most MaxCheckText
	Text    string `json:"text,omitempty"` // Markdown, at most MaxCheckText
}

// CheckRun is a check run to create or update. A Conclusion completes it.
type CheckRun struct {
	Name        string      `json:"name"`
	HeadSHA     string      `json:"head_sha,omitempty"` // the commit checked, on creation only
	ExternalID  string      `json:"external_id,omitempty"`
	DetailsURL  string      `json:"details_url,omitempty"`
	Status      string      `json:"status,omitempty"`
	Conclusion  string      `json:"conclusion,omitempty"`
	StartedAt   *time.Time  `json:"started_at,omitzero"`
	CompletedAt *time.Time  `json:"completed_at,omitzero"`
	Output      CheckOutput `json:"output"`
}

// checkRunRef is the part of the answer that benchwatch keeps.
type checkRunRef struct {
	ID int64 `json:"id"`
}

// CreateCheckRun creates a check run on the commit HeadSHA of the
// repository ("owner/name") with POST /repos/{repo}/check-runs (201), and
// returns its ID. Only a GitHub App can create check runs.
func (c *Client) CreateCheckRun(ctx context.Context, repo string, run CheckRun) (int64, error) {
	var ref checkRunRef
	err := c.do(ctx, http.MethodPost, "/repos/"+repo+"/check-runs", normalize(run), http.StatusCreated, &ref)
	return ref.ID, err
}

// UpdateCheckRun replaces the status, the conclusion and the output of a
// check run with PATCH /repos/{repo}/check-runs/{id} (200). HeadSHA is not
// sent: the commit of a check run never changes.
func (c *Client) UpdateCheckRun(ctx context.Context, repo string, id int64, run CheckRun) error {
	run.HeadSHA = ""
	return c.do(ctx, http.MethodPatch, fmt.Sprintf("/repos/%s/check-runs/%d", repo, id), normalize(run), http.StatusOK, nil)
}

// normalize writes the dates in UTC, to the second, as GitHub documents
// them: 2026-12-16T09:30:00Z.
func normalize(run CheckRun) CheckRun {
	for _, t := range []**time.Time{&run.StartedAt, &run.CompletedAt} {
		if *t != nil {
			*t = new((**t).UTC().Truncate(time.Second))
		}
	}
	return run
}

// Permissions of a user on a repository, as Permission returns them.
const (
	PermissionAdmin = "admin"
	PermissionWrite = "write" // includes the maintain role
	PermissionRead  = "read"  // includes the triage role
	PermissionNone  = "none"
)

// Permission returns the permission of the user login on the repository
// ("owner/name"): admin, write (the maintain role included), read (the
// triage role included) or none, from GET
// /repos/{repo}/collaborators/{login}/permission. A user that GitHub does
// not know as a collaborator has none.
func (c *Client) Permission(ctx context.Context, repo, login string) (string, error) {
	var out struct {
		Permission string `json:"permission"`
	}
	path := fmt.Sprintf("/repos/%s/collaborators/%s/permission", repo, url.PathEscape(login))
	err := c.do(ctx, http.MethodGet, path, nil, http.StatusOK, &out)
	if apiErr, ok := errors.AsType[*APIError](err); ok && apiErr.Status == http.StatusNotFound {
		return PermissionNone, nil
	}
	if err != nil {
		return "", err
	}
	return out.Permission, nil
}

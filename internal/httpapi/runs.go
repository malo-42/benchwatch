package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

// runCursor is the sort key of the list of runs.
type runCursor struct {
	CreatedAt time.Time `json:"t"`
	ID        int64     `json:"i"`
}

// listRuns returns the runs of a repository, the most recent first.
func (s *Server) listRuns(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionRead)
	if err != nil {
		return err
	}
	n, err := pageSize(r, 30, 100)
	if err != nil {
		return err
	}
	p := store.ListRunsParams{RepositoryID: row.Repository.ID, MaxRows: int32(n + 1)}
	var c runCursor
	if ok, err := decodeCursor(r, &c); err != nil {
		return err
	} else if ok {
		p.BeforeCreated, p.BeforeID = &c.CreatedAt, &c.ID
	}
	runs, err := s.store.ListRuns(r.Context(), p)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, paginate(runs, n, runJSON, func(r store.Run) any { return runCursor{r.CreatedAt, r.ID} }))
}

// CreateRun is the body of POST /api/repos/{id}/runs.
type CreateRun struct {
	CommitSHA string `json:"commit_sha"`         // the commit to measure, a full hash
	BaseSHA   string `json:"base_sha"`           // the commit to compare it with, a full hash
	PRNumber  *int32 `json:"pr_number,omitzero"` // the pull request, if any
}

// fullSHA is a full SHA-1 or SHA-256 commit hash.
var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

func (c *CreateRun) validate() []Detail {
	var details []Detail
	c.CommitSHA, c.BaseSHA = strings.ToLower(c.CommitSHA), strings.ToLower(c.BaseSHA)
	for _, f := range []struct{ name, sha string }{{"commit_sha", c.CommitSHA}, {"base_sha", c.BaseSHA}} {
		if !fullSHA.MatchString(f.sha) {
			details = append(details, Detail{Field: f.name, Message: "must be a full commit hash: 40 or 64 hexadecimal digits"})
		}
	}
	if c.CommitSHA != "" && c.CommitSHA == c.BaseSHA {
		details = append(details, Detail{Field: "base_sha", Message: "must differ from commit_sha"})
	}
	if c.PRNumber != nil && *c.PRNumber <= 0 {
		details = append(details, Detail{Field: "pr_number", Message: "must be a positive integer"})
	}
	return details
}

// createRun queues the measurement of a commit against a base. The run and
// its job are created in one transaction: the workers see both or neither.
func (s *Server) createRun(w http.ResponseWriter, r *http.Request) error {
	row, err := s.repo(r, PermissionWrite)
	if err != nil {
		return err
	}
	var req CreateRun
	if err := decodeJSON(w, r, &req); err != nil {
		return err
	}
	if details := req.validate(); len(details) > 0 {
		return invalid(details...)
	}
	run, err := store.InTx(r.Context(), s.store, func(q *store.Queries) (store.Run, error) {
		run, err := q.CreateRun(r.Context(), store.CreateRunParams{
			RepositoryID: row.Repository.ID, CommitSHA: req.CommitSHA, BaseSHA: &req.BaseSHA, PRNumber: req.PRNumber,
		})
		if err != nil {
			return run, err
		}
		if _, err := queue.Enqueue(r.Context(), q, queue.KindMeasure, queue.MeasurePayload{RunID: run.ID}); err != nil {
			return run, err
		}
		return run, queue.Publish(r.Context(), q, run.ID)
	})
	if err != nil {
		return err
	}
	s.log.InfoContext(r.Context(), "run requested", "run", run.ID, "repository", row.Repository.ID, "user", user(r.Context()).ID)
	w.Header().Set("Location", fmt.Sprintf("/api/runs/%d", run.ID))
	return writeJSON(w, http.StatusAccepted, runJSON(run))
}

// visibleRun returns the run if the user can see its repository.
func (s *Server) visibleRun(ctx context.Context, r *http.Request, id int64) (store.Run, error) {
	run, err := s.store.GetRun(ctx, id)
	if err == nil {
		_, err = s.access(r, run.RepositoryID, PermissionRead)
	}
	if errors.Is(err, store.ErrNotFound) {
		return run, notFound("run %d not found", id)
	}
	return run, err
}

// getRun returns a run with its verdicts.
func (s *Server) getRun(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "run")
	if err != nil {
		return err
	}
	run, err := s.visibleRun(r.Context(), r, id)
	if err != nil {
		return err
	}
	rows, err := s.store.ListRunComparisons(r.Context(), run.ID)
	if err != nil {
		return err
	}
	d := RunDetail{Run: runJSON(run), Summary: make(map[string]int), Comparisons: make([]Comparison, 0, len(rows))}
	for _, c := range rows {
		d.Comparisons = append(d.Comparisons, comparisonJSON(c.Comparison, int(c.Findings)))
		d.Summary[c.Comparison.Verdict]++
		if d.BaseRunID == nil {
			d.BaseRunID = &c.Comparison.BaseRunID
		}
	}
	return writeJSON(w, http.StatusOK, d)
}

// getComparison returns a comparison with its probable causes.
func (s *Server) getComparison(w http.ResponseWriter, r *http.Request) error {
	id, err := pathID(r, "comparison")
	if err != nil {
		return err
	}
	c, err := s.store.GetComparison(r.Context(), id)
	if err == nil {
		_, err = s.visibleRun(r.Context(), r, c.HeadRunID)
	}
	if errors.Is(err, store.ErrNotFound) || isNotFound(err) {
		return notFound("comparison %d not found", id)
	}
	if err != nil {
		return err
	}
	fs, err := s.store.ListFindings(r.Context(), c.ID)
	if err != nil {
		return err
	}
	d := ComparisonDetail{Comparison: comparisonJSON(c, len(fs)), Findings: make([]Finding, 0, len(fs))}
	for _, f := range fs {
		d.Findings = append(d.Findings, findingJSON(f))
	}
	return writeJSON(w, http.StatusOK, d)
}

// isNotFound reports an API error with the status 404.
func isNotFound(err error) bool {
	e, ok := errors.AsType[*Error](err)
	return ok && e.Status == http.StatusNotFound
}

package queue

import (
	"context"

	"github.com/malo-42/benchwatch/internal/store"
)

// Kinds of jobs. The API and the worker enqueue them, the worker runs them.
const (
	// KindMeasure measures a run against its base.
	KindMeasure = "measure"
	// KindPublish publishes the state of a run on GitHub: its check run,
	// and the comment of its pull request once it is done.
	KindPublish = "publish"
	// KindApprove checks that the user who approved a waiting run may do
	// so, and queues it if they may.
	KindApprove = "approve"
)

// ApprovalLabel is the label with which a maintainer approves the
// measurement of a pull request from a fork, one commit at a time.
const ApprovalLabel = "benchwatch:run"

// MeasurePayload is the payload of a measure job.
type MeasurePayload struct {
	RunID int64 `json:"run_id"` // a run with a base_sha
	// MergeBase measures the run against the merge base of its base_sha
	// and its commit, like GitHub shows a pull request, instead of
	// base_sha itself.
	MergeBase bool `json:"merge_base,omitzero"`
}

// PublishPayload is the payload of a publish job.
type PublishPayload struct {
	RunID int64 `json:"run_id"`
}

// ApprovePayload is the payload of an approve job.
type ApprovePayload struct {
	RunID int64  `json:"run_id"` // a waiting run
	Login string `json:"login"`  // the GitHub user who approved it
}

// publishAttempts lets a publication wait about 20 minutes for GitHub
// (10 s, 20 s, 40 s… between the attempts).
const publishAttempts = 8

// Publish enqueues the publication of the state of a run, after each
// change of its status. A publication sends the state that the run has
// when it runs, so that the last one is always right; it retries for about
// 20 minutes if GitHub does not answer.
func Publish(ctx context.Context, q *store.Queries, runID int64) error {
	_, err := enqueueAttempts(ctx, q, KindPublish, PublishPayload{RunID: runID}, new(int32(publishAttempts)))
	return err
}

package queue

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/malo-42/benchwatch/internal/store"
)

// Channel is the NOTIFY channel on which the jobs table announces every job
// that becomes ready. The payload is the kind of the job.
const Channel = "jobs"

// maxErrorLen is the maximum length of the error kept with a job.
const maxErrorLen = 4096

var (
	// ErrPermanent marks a failure that retrying cannot fix: the job fails
	// at once. Wrap it with Permanent.
	ErrPermanent = errors.New("queue: permanent failure")
	// ErrLost is returned when the worker no longer holds the job: it was
	// given to another worker because this one stopped telling it was alive.
	ErrLost = errors.New("queue: job no longer held by this worker")
)

// Permanent wraps err so that the job fails without being retried.
func Permanent(err error) error {
	return fmt.Errorf("%w: %w", ErrPermanent, err)
}

// Enqueue adds a job of the given kind, with payload encoded in JSON, ready
// at once, with 3 attempts. q may run in a transaction: the job then
// exists, and the workers are woken, only when the transaction commits.
func Enqueue(ctx context.Context, q *store.Queries, kind string, payload any) (store.Job, error) {
	return enqueueAttempts(ctx, q, kind, payload, nil)
}

// enqueueAttempts is Enqueue with a number of attempts; nil keeps the default.
func enqueueAttempts(ctx context.Context, q *store.Queries, kind string, payload any, attempts *int32) (store.Job, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return store.Job{}, fmt.Errorf("queue: payload of %s: %w", kind, err)
	}
	job, err := q.EnqueueJob(ctx, store.EnqueueJobParams{Kind: kind, Payload: data, MaxAttempts: attempts})
	if err != nil {
		return store.Job{}, fmt.Errorf("queue: enqueue %s: %w", kind, err)
	}
	return job, nil
}

// Queue takes and settles jobs on behalf of one worker.
type Queue struct {
	q      *store.Queries
	worker string
}

// New returns the queue of the worker named worker, which must be unique
// among the running workers (the host name and the process ID, for
// example).
func New(q *store.Queries, worker string) *Queue {
	return &Queue{q: q, worker: worker}
}

// Worker returns the name of the worker.
func (q *Queue) Worker() string {
	return q.worker
}

// Claim takes the oldest ready job of one of the kinds and counts an
// attempt. ok is false if no job is ready.
func (q *Queue) Claim(ctx context.Context, kinds ...string) (job store.Job, ok bool, err error) {
	job, err = q.q.ClaimJob(ctx, store.ClaimJobParams{Worker: q.worker, Kinds: kinds})
	if errors.Is(err, store.ErrNotFound) {
		return store.Job{}, false, nil
	}
	if err != nil {
		return store.Job{}, false, fmt.Errorf("queue: claim: %w", err)
	}
	return job, true, nil
}

// Touch tells that the worker still runs the job. ErrLost: it no longer
// holds it.
func (q *Queue) Touch(ctx context.Context, job store.Job) error {
	n, err := q.q.TouchJob(ctx, store.TouchJobParams{ID: job.ID, Worker: q.worker})
	return q.settled(job, "touch", n, err)
}

// Complete marks the job done.
func (q *Queue) Complete(ctx context.Context, job store.Job) error {
	n, err := q.q.CompleteJob(ctx, store.CompleteJobParams{ID: job.ID, Worker: q.worker})
	return q.settled(job, "complete", n, err)
}

// Retry puts the job back in the queue, ready after delay, with cause as
// its last error.
func (q *Queue) Retry(ctx context.Context, job store.Job, delay time.Duration, cause error) error {
	n, err := q.q.RetryJob(ctx, store.RetryJobParams{
		ID: job.ID, Worker: q.worker, DelaySeconds: delay.Seconds(), LastError: errorText(cause),
	})
	return q.settled(job, "retry", n, err)
}

// Fail marks the job failed, with cause as its last error.
func (q *Queue) Fail(ctx context.Context, job store.Job, cause error) error {
	n, err := q.q.FailJob(ctx, store.FailJobParams{ID: job.ID, Worker: q.worker, LastError: errorText(cause)})
	return q.settled(job, "fail", n, err)
}

// Release gives the job back, ready at once, without counting the attempt:
// the worker is stopping, the job did not fail.
func (q *Queue) Release(ctx context.Context, job store.Job) error {
	n, err := q.q.ReleaseJob(ctx, store.ReleaseJobParams{ID: job.ID, Worker: q.worker})
	return q.settled(job, "release", n, err)
}

// RequeueStale takes back the running jobs whose worker has not touched
// them for longer than after, from any worker: queued again if they have
// attempts left, failed otherwise. It returns their number.
func (q *Queue) RequeueStale(ctx context.Context, after time.Duration) (int64, error) {
	n, err := q.q.RequeueStaleJobs(ctx, after.Seconds())
	if err != nil {
		return 0, fmt.Errorf("queue: requeue stale jobs: %w", err)
	}
	return n, nil
}

// settled turns the result of an update of one job into an error.
func (q *Queue) settled(job store.Job, op string, rows int64, err error) error {
	if err != nil {
		return fmt.Errorf("queue: %s job %d: %w", op, job.ID, err)
	}
	if rows == 0 {
		return fmt.Errorf("%w: %s job %d", ErrLost, op, job.ID)
	}
	return nil
}

// Backoff returns the delay before attempt+1 after attempt failed: 10s,
// 20s, 40s… up to 10 minutes.
func Backoff(attempt int) time.Duration {
	const first, ceiling = 10 * time.Second, 10 * time.Minute
	if attempt < 1 {
		return first
	}
	if attempt > 10 {
		return ceiling
	}
	return min(first<<(attempt-1), ceiling)
}

// errorText returns the message of err, cut to maxErrorLen bytes on a
// character boundary.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) <= maxErrorLen {
		return msg
	}
	cut := maxErrorLen - len("…")
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return strings.ToValidUTF8(msg[:cut], "") + "…"
}

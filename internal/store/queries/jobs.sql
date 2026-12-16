-- name: EnqueueJob :one
INSERT INTO jobs (kind, payload, run_after, max_attempts)
VALUES (@kind, @payload, coalesce(sqlc.narg(run_after)::timestamptz, now()),
        coalesce(sqlc.narg(max_attempts)::integer, 3))
RETURNING *;

-- name: GetJob :one
SELECT * FROM jobs WHERE id = @id;

-- name: ClaimJob :one
-- ClaimJob locks the oldest ready job of one of the kinds for the worker.
-- SKIP LOCKED lets concurrent workers take different jobs without waiting
-- for each other. No row: no job is ready.
UPDATE jobs
SET status = 'running', attempts = attempts + 1, locked_by = @worker::text,
    locked_at = now(), updated_at = now()
WHERE id = (
    SELECT id FROM jobs
    WHERE status = 'queued' AND run_after <= now() AND kind = ANY (@kinds::text[])
    ORDER BY run_after, id
    LIMIT 1
    FOR UPDATE SKIP LOCKED
)
RETURNING *;

-- name: TouchJob :execrows
-- TouchJob tells that the worker still runs the job.
UPDATE jobs SET locked_at = now()
WHERE id = @id AND status = 'running' AND locked_by = @worker::text;

-- name: CompleteJob :execrows
UPDATE jobs
SET status = 'done', locked_by = NULL, locked_at = NULL, last_error = '', updated_at = now()
WHERE id = @id AND status = 'running' AND locked_by = @worker::text;

-- name: RetryJob :execrows
-- RetryJob puts the job back in the queue, ready after delay_seconds.
UPDATE jobs
SET status = 'queued', locked_by = NULL, locked_at = NULL, last_error = @last_error,
    run_after = now() + make_interval(secs => @delay_seconds::float8), updated_at = now()
WHERE id = @id AND status = 'running' AND locked_by = @worker::text;

-- name: ReleaseJob :execrows
-- ReleaseJob gives back a job the worker could not finish because it is
-- stopping: ready again at once, and the attempt does not count.
UPDATE jobs
SET status = 'queued', attempts = attempts - 1, locked_by = NULL, locked_at = NULL, updated_at = now()
WHERE id = @id AND status = 'running' AND locked_by = @worker::text;

-- name: FailJob :execrows
UPDATE jobs
SET status = 'failed', locked_by = NULL, locked_at = NULL, last_error = @last_error, updated_at = now()
WHERE id = @id AND status = 'running' AND locked_by = @worker::text;

-- name: RequeueStaleJobs :execrows
-- RequeueStaleJobs takes back the jobs of workers that stopped telling they
-- were alive (killed, machine lost): queued again if they have attempts
-- left, failed otherwise.
UPDATE jobs
SET status = CASE WHEN attempts < max_attempts THEN 'queued' ELSE 'failed' END,
    last_error = 'worker ' || locked_by || ' stopped responding',
    locked_by = NULL, locked_at = NULL, updated_at = now()
WHERE status = 'running' AND locked_at < now() - make_interval(secs => @stale_seconds::float8);

-- name: JobStats :many
-- JobStats counts the jobs that are not finished, by kind and state, for
-- the metrics of the queue: running, ready (queued, run_after passed) or
-- delayed (queued, waiting for the backoff of a retry). waited_seconds is
-- the time since the run_after of the oldest job of the group.
SELECT kind,
       (CASE WHEN status = 'running' THEN 'running'
             WHEN run_after <= now() THEN 'ready'
             ELSE 'delayed' END)::text AS state,
       count(*) AS jobs,
       extract(epoch FROM now() - min(run_after))::float8 AS waited_seconds
FROM jobs
WHERE status IN ('queued', 'running')
GROUP BY 1, 2
ORDER BY 1, 2;

-- name: CreateRun :one
INSERT INTO runs (repository_id, commit_sha, base_sha, pr_number)
VALUES (@repository_id, @commit_sha, sqlc.narg(base_sha), sqlc.narg(pr_number))
RETURNING *;

-- name: GetRun :one
SELECT * FROM runs WHERE id = @id;

-- name: StartRun :one
-- StartRun moves a queued run to running. base_sha, if given, replaces the
-- base: the merge base that the worker found. committed_at is the date of
-- the commit, if the worker could read it. No row: the run is not queued.
UPDATE runs
SET status = 'running', started_at = now(), go_version = @go_version,
    base_sha = coalesce(sqlc.narg(base_sha), base_sha),
    committed_at = coalesce(sqlc.narg(committed_at), committed_at)
WHERE id = @id AND status = 'queued'
RETURNING *;

-- name: FinishRun :one
-- FinishRun ends a queued or running run with the status done or failed
-- (a run may fail before it starts). No row: the run is already over.
UPDATE runs
SET status = @status, error = @error, started_at = coalesce(started_at, now()), finished_at = now()
WHERE id = @id AND status IN ('queued', 'running') AND @status::text IN ('done', 'failed')
RETURNING *;

-- name: ListRuns :many
-- ListRuns returns the runs of a repository, most recent first, after the
-- cursor (before_created, before_id) if it is given.
SELECT * FROM runs
WHERE repository_id = @repository_id
  AND (sqlc.narg(before_created)::timestamptz IS NULL
       OR (created_at, id) < (sqlc.narg(before_created)::timestamptz, sqlc.narg(before_id)::bigint))
ORDER BY created_at DESC, id DESC
LIMIT @max_rows;

-- name: ResetRun :one
-- ResetRun puts a running run back in the queue, for a new attempt. No row:
-- the run is not running.
UPDATE runs
SET status = 'queued', started_at = NULL, go_version = '', error = ''
WHERE id = @id AND status = 'running'
RETURNING *;

-- name: RecordRun :one
-- RecordRun stores a run measured as part of another one, like the base of
-- a pull request measured alternately with its head: it is done at once.
INSERT INTO runs (repository_id, commit_sha, status, go_version, started_at, finished_at, committed_at)
VALUES (@repository_id, @commit_sha, 'done', @go_version, @started_at, now(), sqlc.narg(committed_at))
RETURNING *;

-- name: CreateWaitingRun :one
-- CreateWaitingRun creates a run that waits for a maintainer's approval.
INSERT INTO runs (repository_id, commit_sha, base_sha, pr_number, status)
VALUES (@repository_id, @commit_sha, @base_sha, @pr_number, 'waiting')
RETURNING *;

-- name: ApproveRun :one
-- ApproveRun puts a waiting run in the queue. No row: the run is not
-- waiting.
UPDATE runs SET status = 'queued'
WHERE id = @id AND status = 'waiting'
RETURNING *;

-- name: FindRun :one
-- FindRun returns the latest run of the commit for the pull request, or
-- outside of any pull request when pr_number is NULL, that may still
-- give results: not failed nor cancelled.
SELECT * FROM runs
WHERE repository_id = @repository_id AND commit_sha = @commit_sha
  AND pr_number IS NOT DISTINCT FROM sqlc.narg(pr_number)::integer
  AND status NOT IN ('failed', 'cancelled')
ORDER BY id DESC
LIMIT 1;

-- name: CancelRuns :many
-- CancelRuns cancels the runs of a pull request that have not started,
-- except the run keep (0 cancels them all), and returns their IDs.
UPDATE runs
SET status = 'cancelled', error = @reason, finished_at = now()
WHERE repository_id = @repository_id AND pr_number = @pr_number
  AND status IN ('waiting', 'queued') AND id <> @keep
RETURNING id;

-- name: HasNewerDoneRun :one
-- HasNewerDoneRun reports whether a newer run of the same pull request is
-- done: its results replace those of the run.
SELECT EXISTS (
    SELECT 1 FROM runs newer
    WHERE newer.repository_id = @repository_id AND newer.pr_number = @pr_number
      AND newer.status = 'done' AND newer.id > @id
);

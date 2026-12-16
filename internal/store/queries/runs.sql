-- name: CreateRun :one
INSERT INTO runs (repository_id, commit_sha, base_sha, pr_number)
VALUES (@repository_id, @commit_sha, sqlc.narg(base_sha), sqlc.narg(pr_number))
RETURNING *;

-- name: GetRun :one
SELECT * FROM runs WHERE id = @id;

-- name: StartRun :one
-- StartRun moves a queued run to running. No row: the run is not queued.
UPDATE runs
SET status = 'running', started_at = now(), go_version = @go_version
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
INSERT INTO runs (repository_id, commit_sha, status, go_version, started_at, finished_at)
VALUES (@repository_id, @commit_sha, 'done', @go_version, @started_at, now())
RETURNING *;

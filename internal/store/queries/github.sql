-- name: LockPublication :exec
-- LockPublication makes the publications that share a key wait for each
-- other until the end of the transaction, so that two workers never
-- create two check runs for one run, nor two comments on one pull
-- request.
SELECT pg_advisory_xact_lock(hashtextextended('benchwatch.publish:' || @key::text, 0));

-- name: GetGitHubCheck :one
SELECT * FROM github_checks WHERE run_id = @run_id;

-- name: SaveGitHubCheck :exec
INSERT INTO github_checks (run_id, check_run_id, digest)
VALUES (@run_id, @check_run_id, @digest)
ON CONFLICT (run_id) DO UPDATE
SET check_run_id = excluded.check_run_id, digest = excluded.digest, updated_at = now();

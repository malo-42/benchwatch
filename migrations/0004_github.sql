-- benchwatch as a GitHub App: a pull request from a fork waits for a
-- maintainer before it runs, a newer commit cancels the runs it makes
-- useless, and the worker remembers the check run it publishes for a run.

-- waiting: a pull request from a fork waits for a maintainer's approval.
-- cancelled: a newer commit, or the closing of the pull request, made the
-- run useless before it started.
ALTER TABLE runs DROP CONSTRAINT runs_status_check;
ALTER TABLE runs ADD CONSTRAINT runs_status_check
    CHECK (status IN ('waiting', 'queued', 'running', 'done', 'failed', 'cancelled'));

-- A run has a start date once a worker took it, and an end date once it
-- is over, and only then. A cancelled run never started.
ALTER TABLE runs DROP CONSTRAINT runs_check;
ALTER TABLE runs ADD CONSTRAINT runs_started_check
    CHECK ((status IN ('waiting', 'queued', 'cancelled')) = (started_at IS NULL));
ALTER TABLE runs DROP CONSTRAINT runs_check1;
ALTER TABLE runs ADD CONSTRAINT runs_finished_check
    CHECK ((status IN ('done', 'failed', 'cancelled')) = (finished_at IS NOT NULL));

-- The runs of a pull request, newest first.
CREATE INDEX runs_pull_request ON runs (repository_id, pr_number, id DESC)
WHERE pr_number IS NOT NULL;

-- The check run published on GitHub for a run. digest is the SHA-256 of
-- what was published last: an unchanged state is not sent again.
CREATE TABLE github_checks (
    run_id       bigint PRIMARY KEY REFERENCES runs (id) ON DELETE CASCADE,
    check_run_id bigint NOT NULL,
    digest       bytea NOT NULL CHECK (length(digest) = 32),
    updated_at   timestamptz NOT NULL DEFAULT now()
);

-- The job queue. Workers take jobs with SELECT ... FOR UPDATE SKIP LOCKED,
-- and every job that becomes ready wakes them with NOTIFY jobs.

CREATE TABLE jobs (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind         text NOT NULL CHECK (kind <> ''),
    payload      jsonb NOT NULL DEFAULT '{}',
    status       text NOT NULL DEFAULT 'queued'
                 CHECK (status IN ('queued', 'running', 'done', 'failed')),
    attempts     integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    max_attempts integer NOT NULL DEFAULT 3 CHECK (max_attempts > 0),
    run_after    timestamptz NOT NULL DEFAULT now(),
    locked_by    text,
    locked_at    timestamptz,
    last_error   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    -- A job is locked by a worker exactly while it runs.
    CHECK ((status = 'running') = (locked_by IS NOT NULL)),
    CHECK ((locked_by IS NULL) = (locked_at IS NULL))
);

-- The next job to take: the oldest ready one. Partial indexes stay small
-- however many finished jobs the table keeps.
CREATE INDEX jobs_ready ON jobs (run_after, id) WHERE status = 'queued';
CREATE INDEX jobs_running ON jobs (locked_at) WHERE status = 'running';

-- NOTIFY is transactional: workers are woken when the transaction that
-- queued the job commits, never before.
CREATE FUNCTION notify_job() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('jobs', NEW.kind);
    RETURN NULL;
END
$$;

CREATE TRIGGER jobs_notify
AFTER INSERT OR UPDATE OF status ON jobs
FOR EACH ROW WHEN (NEW.status = 'queued')
EXECUTE FUNCTION notify_job();

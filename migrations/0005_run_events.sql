-- Live events of the runs, for the dashboard: each new run and each change
-- of the status of a run is announced on the channel run_events, when its
-- transaction commits. The worker sends the progress of a measurement on
-- the same channel (store.SendRunEvent).

CREATE FUNCTION notify_run_event() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('run_events', json_build_object(
        'run_id', NEW.id, 'repository_id', NEW.repository_id, 'status', NEW.status)::text);
    RETURN NULL;
END
$$;

CREATE TRIGGER runs_notify
AFTER INSERT ON runs
FOR EACH ROW EXECUTE FUNCTION notify_run_event();

CREATE TRIGGER runs_notify_status
AFTER UPDATE OF status ON runs
FOR EACH ROW WHEN (OLD.status IS DISTINCT FROM NEW.status)
EXECUTE FUNCTION notify_run_event();

-- name: NotifyRunEvent :exec
-- NotifyRunEvent sends payload, a JSON RunEvent, on the channel run_events.
-- Inside a transaction, it is sent when the transaction commits.
SELECT pg_notify('run_events', @payload::text);

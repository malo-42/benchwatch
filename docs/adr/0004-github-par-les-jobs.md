# ADR 0004: The worker publishes to GitHub through jobs

**Status:** accepted

## Context

benchwatch publishes the state of each run on GitHub: a check run that moves from queued to in progress, then to success or failure, and a comment on the pull request. These states change in two processes. The API creates and cancels runs when webhooks arrive, and the worker starts and finishes them.

GitHub can be slow, can limit the rate of an App, or can be down for a while. Meanwhile, the API must answer a webhook within 10 seconds, or GitHub counts the delivery as failed. A measurement takes minutes and must not be lost or run again because of a failed call.

## Decision

Only the worker publishes to GitHub, and only through `publish` jobs of the queue ([ADR 0001](0001-postgresql-seul-canal.md)):

- Every change of the status of a run enqueues a `publish` job of that run, in the same transaction as the change: the API when it creates or cancels a run, the worker when it starts, finishes or gives back a run.
- A `publish` job does not carry the state to publish. It reads the run as it is when the job runs, builds the check run and the comment, and sends them only if they differ from the last publication, whose SHA-256 is kept in `github_checks`.
- The publications of a pull request hold an advisory lock in PostgreSQL, so that two workers never create two check runs or two comments for it.
- The `publish` and `approve` jobs have their own pool of two workers, so they never wait behind a measurement. A `publish` job has 8 attempts.

The API only calls GitHub to sign a user in. A person is waiting for that answer, and it cannot be postponed.

## Alternatives considered

- **Call GitHub from the webhook handler**: rejected. The answer to GitHub would depend on GitHub itself, and a failed call would be lost, because GitHub does not deliver a webhook again on its own.
- **Call GitHub at the end of the measure job**: rejected. A GitHub outage would fail or retry a measurement of several minutes, and the queued and cancelled states, which the API creates, would have no one to publish them.
- **Put the state to publish in the job payload**: rejected. Jobs can run out of order after retries, and an old state could overwrite a newer one. Reading the run when the job runs always publishes the latest state.

## Consequences

- No measurement is lost or measured again because of GitHub. A publication that fails is retried with backoff, and the run is not affected.
- Publishing is idempotent: running a `publish` job twice, or for a state already sent, sends nothing.
- A check run appears a moment after the webhook, once a worker takes the job, not inside the answer to the webhook.
- Without a GitHub App, `publish` jobs complete without doing anything. The same binaries serve installations with and without GitHub.

# ADR 0001: PostgreSQL is the only channel between API and worker

**Status:** accepted

## Context

benchwatch has two server binaries. `cmd/api` receives GitHub webhooks and must answer within seconds. `cmd/worker` measures benchmarks, which takes minutes. They need to hand jobs over and share results, and either one may restart at any time (deploy, crash, scaling).

## Decision

The API and the worker never call each other. The API writes jobs into a `jobs` table in PostgreSQL; workers claim them with `SELECT … FOR UPDATE SKIP LOCKED` and are woken up by `LISTEN/NOTIFY`. Results are written back to PostgreSQL, where the API reads them.

## Alternatives considered

- **A message broker (RabbitMQ, Redis, NATS)**: rejected. It adds a second stateful service to run and back up, and a job could be acknowledged in the broker but missing in the database.
- **Direct HTTP or gRPC between API and worker**: rejected. The API would need to know where workers are, and a job would be lost if the worker restarts mid-request.

## Consequences

- One stateful dependency only: `docker compose up` stays simple.
- Jobs survive restarts, and enqueuing a job can share a transaction with other writes.
- Throughput is limited by PostgreSQL, which is far more than enough for jobs that take minutes each.
- Real-time progress also goes through the database, adding a little latency to the dashboard.

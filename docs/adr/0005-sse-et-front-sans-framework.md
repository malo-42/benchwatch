# ADR 0005: Server-sent events, and a dashboard without a framework

**Status:** accepted

## Context

A measurement takes minutes. The dashboard must show where a run is (fetching, compiling, round 3 of 10, explaining) and its verdicts as soon as they exist, without the user reloading the page. The API and the worker never call each other ([ADR 0001](0001-postgresql-seul-canal.md)), so the news has to go through PostgreSQL.

The dashboard itself is small: four pages that read the API, a chart and a live progress bar. It is served by `cmd/api` and must not make `go install` need anything but Go.

## Decision

**Events.** PostgreSQL announces each new run and each change of status on the channel `run_events`, with a trigger, and the worker announces its phases on the same channel. Each API process holds one connection in `LISTEN` and hands each event to the open streams of its run. A stream that does not keep up is never waited for: it reads its run again from the database instead.

**Server-sent events.** `GET /api/runs/{id}/events` sends the run, then each change of status and each phase, as `text/event-stream`. The browser reads it with `EventSource`, which reconnects by itself; the stream starts with the current state, so nothing is lost across a reconnection.

**A dashboard without a framework.** TypeScript in `strict` mode, built by Vite, with a client generated from the OpenAPI description. The DOM is built by a 60-line helper that only creates text nodes. The build is committed and embedded in the binary with `go:embed`.

## Alternatives considered

- **WebSocket**: rejected. The traffic only goes from the server to the browser. Server-sent events are plain HTTP: they go through the same middlewares (session, rate limit, logs), through proxies, and reconnect without code.
- **Polling `GET /api/runs/{id}`**: rejected. Every open page would query the database every few seconds, and still show the progress late.
- **One `LISTEN` connection per stream**: rejected. A hundred open pages would take a hundred database connections; one per process is enough.
- **React, Vue or Svelte**: rejected for now. Four pages do not need a virtual DOM, and every dependency is code that can break and must be audited. The typed client and the strict compiler catch the mistakes that matter: a field renamed in the API.
- **Building the dashboard in `go generate` or at `go install`**: rejected. Go users would need Node.js. Committing `web/dist` costs a few kilobytes per change, and `make web-check` fails when it is out of date.

## Consequences

- Live updates cost one database connection per API process, whatever the number of viewers.
- PostgreSQL drops a notification when nobody listens: an API that reconnects marks every stream stale, and each one reads its run again.
- The worker's progress is best effort: a failed announcement does not fail the measurement.
- A change of the API must be followed by `make web`, which regenerates the client; the type check shows every page that must change.

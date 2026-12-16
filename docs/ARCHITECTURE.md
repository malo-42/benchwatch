# benchwatch architecture

## Overview

benchwatch runs the Go benchmarks of a repository on every pull request and detects performance regressions with sound statistics.
When a benchmark gets slower, it explains why by crossing compiler decisions (escape analysis, inlining) with CPU and memory profiles.
It ships as a standalone CLI, `bw`, and as a service made of a GitHub App, an API and workers.

```mermaid
flowchart LR
    GH[GitHub] -- webhooks --> API[cmd/api]
    API -- sign-in --> GH
    B[Browser] -- dashboard, REST, SSE --> API
    API <-- jobs, results --> PG[(PostgreSQL)]
    W[cmd/worker] <-- jobs, results --> PG
    W -- runs code in --> D[Docker containers]
    W -- checks, comments --> GH
    BW[cmd/bw] -- local git repo --> BW
```

## Binaries

| Binary | Role | May touch | Must not touch |
| --- | --- | --- | --- |
| `cmd/bw` | Compares two versions of the code locally, with no server. | Git, the Go toolchain, the local filesystem | PostgreSQL, Docker, the HTTP API |
| `cmd/api` | Receives webhooks, signs users in, serves the REST API, real-time events and the frontend. | PostgreSQL, the GitHub API for sign-in only | Docker, untrusted code |
| `cmd/worker` | Takes jobs from the queue, measures, compares and explains. | PostgreSQL, Docker, the GitHub API | Incoming HTTP traffic, but for its private admin address |

`cmd/api` and `cmd/worker` never call each other: they only talk through PostgreSQL.

## Packages

| Package | Role |
| --- | --- |
| `internal/bench` | Runs Go benchmarks and parses their results. |
| `internal/stats` | Compares two series of measurements. |
| `internal/workspace` | Prepares the code versions to compare. |
| `internal/explain` | Finds the probable cause of a regression. |
| `internal/github` | Talks to the GitHub API as an App or a user, and verifies webhooks. |
| `internal/sandbox` | Runs untrusted code in a disposable container. |
| `internal/store` | Provides access to the database ([data model](database.md)). |
| `internal/queue` | Manages the job queue in PostgreSQL. |
| `internal/config` | Loads and validates the configuration. |
| `internal/httpapi` | Serves the REST API, webhooks, real-time events and the dashboard. |
| `web` | The dashboard, in TypeScript, and its build embedded with `go:embed`. |
| `internal/admin` | Serves the metrics, profiles and health checks of the API and the worker on a private address. |

Dependency rules, enforced by `depguard` in `.golangci.yml`:

- **stats-pur**: `internal/stats` only depends on the standard library.
- **coeur**: `internal/bench`, `internal/stats` and `internal/explain` do not depend on infrastructure (`store`, `queue`, `httpapi`, `github`, `sandbox`, `config`).
- **cli-autonome**: `cmd/bw` does not import `store`, `queue`, `httpapi`, `sandbox` or `config`, so it runs without a server or Docker.

## Comparison pipeline

| Step | What happens | Package |
| --- | --- | --- |
| 1. Versions | Resolve `main`, `.`, `pr:12`… and extract each one into a temporary directory (git worktree or copy). | `workspace` |
| 2. Build | Compile one test binary per version with `go test -c`. | `bench` |
| 3. Measure | Run both binaries alternately (A, B, A, B…) and parse the output. | `bench` |
| 4. Compare | Test each benchmark with Mann-Whitney and the regression threshold. | `stats` |
| 5. Explain | For regressions, diff compiler decisions and pprof profiles. | `explain` |
| 6. Report | Print the verdict first, then the evidence (terminal, PR comment or check). | `cmd/bw`, `github` |

## Pull request flow

```mermaid
sequenceDiagram
    participant GH as GitHub
    participant API as cmd/api
    participant PG as PostgreSQL
    participant W as cmd/worker
    participant D as Docker

    GH->>API: 1. webhook (signed pull_request event)
    API->>API: 2. verify signature
    API->>PG: 2. run, measure job and publish job, one transaction
    API-->>GH: 2. 202 Accepted
    PG-->>W: 3. NOTIFY, worker takes the job
    W->>D: 3. build and run base and PR alternately (no network)
    D-->>W: 3. raw samples
    W->>W: 4. compare series, verdict per benchmark
    W->>W: 5. if regression, find probable cause
    W->>PG: store results and a publish job
    W->>GH: 6. check (green or red) and single PR comment
```

Every step runs today, and the dashboard follows each run live. The GitHub App is described in [github-app.md](github-app.md), the job queue, the worker pools and the measure and publish jobs in [worker.md](worker.md), the REST API that serves the results in [api.md](api.md), and the dashboard in [dashboard.md](dashboard.md). Only the worker publishes to GitHub, through `publish` jobs ([ADR 0004](adr/0004-github-par-les-jobs.md)).

## REST API

`cmd/api` builds its dependencies by hand in `main.go` (store, `httpapi.Server`, `http.Server`) and serves `internal/httpapi`. Each request goes through the same chain:

| Layer | Role |
| --- | --- |
| request ID | reuses a valid `X-Request-ID` or creates one, sends it back, puts it in the context |
| log | one `slog` line per request, with the route pattern, the status, the duration and the user |
| recover | a panic becomes a `500` and a log line with the stack |
| router | `http.ServeMux`; an unknown path or method gets the JSON error format too |
| rate limit | a token bucket per client address (`/api` and `/auth`) |
| cross-origin | `http.CrossOriginProtection` refuses `POST` and `PATCH` from other origins |
| timeout | a 10 s context, passed down to the database |
| session | the `bw_session` cookie, looked up by its hash; the user goes in the context |

`POST /webhooks/github` only gets the timeout: GitHub is not rate limited, and the signature of each delivery replaces the session.

`GET /api/runs/{id}/events` streams the life of a run as server-sent events. PostgreSQL announces each new run and each change of status on the channel `run_events` (a trigger), and the worker its phases; one connection per API process listens and fans the events out to the streams of each run, without ever waiting for a slow one ([ADR 0005](adr/0005-sse-et-front-sans-framework.md)). Every `GET` outside `/api`, `/auth` and `/webhooks` gets the dashboard, embedded in the binary ([dashboard.md](dashboard.md)).

Handlers return an error instead of writing one; a single function turns any error into the JSON error format, and hides the details of unexpected ones. Repositories that a user cannot see answer `404`, like those that do not exist.

## Security

The measured code comes from strangers: a pull request can contain anything, including code that reads secrets or attacks the network.
That is why it only runs inside a disposable container with no network (`--network none`), limited CPU, memory and processes, a read-only filesystem, a non-root user and no Linux capabilities. Dependencies are downloaded in a separate preparation step, before the network is cut.

`internal/sandbox` implements this with the Docker SDK, removes every container even on errors or cancellation, and finds orphans by their label so that the worker can remove them at startup ([details](sandbox.md)).

Pull requests from forks run only when their author is an owner, a member or a collaborator of the repository, or once a maintainer adds the label `benchwatch:run` ([details](github-app.md#pull-requests-from-forks)). Webhooks are refused without a valid HMAC signature. The worker fetches private repositories with a short-lived token, limited to one repository and to reading its contents, that never appears in a command line or a file.

## Deployment and operations

`docker compose up` runs PostgreSQL, the API and the worker on one machine, from images built by the [Dockerfile](../Dockerfile): distroless, the API as an unprivileged user. The worker creates the measurement containers with the Docker of the host, through its socket, and runs them as an unprivileged user ([ADR 0006](adr/0006-docker-de-l-hote.md)). Two profiles add Caddy, for HTTPS with a certificate from Let's Encrypt, and Prometheus, with alerts ([deploy.md](deploy.md)).

Each binary serves a second HTTP server, its admin address, that users never reach: Prometheus metrics, `pprof` profiles, `/healthz` and `/readyz`. The API counts its requests by route, the worker its jobs by kind and outcome, and reports the queue as PostgreSQL sees it ([operations.md](operations.md)).

GitHub Actions checks every push to `main` and every pull request: `go vet`, `golangci-lint`, `go test -race` against PostgreSQL, `govulncheck`, the checks of the dashboard, and the whole stack started with `docker compose up`. A tag `v1.2.3` publishes the images on ghcr.io and a GitHub release with the archives of `bw` ([release.md](release.md)).

## Decisions

- [ADR 0001: PostgreSQL is the only channel between API and worker](adr/0001-postgresql-seul-canal.md)
- [ADR 0002: Regressions are judged with Mann-Whitney and a 5% threshold](adr/0002-mann-whitney.md)
- [ADR 0003: The CLI comes first](adr/0003-cli-d-abord.md)
- [ADR 0004: The worker publishes to GitHub through jobs](adr/0004-github-par-les-jobs.md)
- [ADR 0005: Server-sent events, and a dashboard without a framework](adr/0005-sse-et-front-sans-framework.md)
- [ADR 0006: The worker drives the Docker of its host](adr/0006-docker-de-l-hote.md)

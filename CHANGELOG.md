# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [1.0.2] - 2026-12-16

benchwatch joins the GitHub Marketplace, the tag `v1` follows the latest 1.x version, and the README is written for every user, from newcomers to Go benchmarks to experts. The code of `bw`, the API and the worker does not change.

### Added

- The action is on the GitHub Marketplace. [docs/release.md](docs/release.md#the-github-marketplace) explains how to publish each release there.
- The tag `v1` follows the latest 1.x version: `uses: malo-42/benchwatch@v1` in a workflow. The Release workflow moves it at each release (`scripts/move-major-tag.sh`).
- `CONTRIBUTING.md`: how benchwatch is built, how to set up a machine and run the checks, and the conventions of a change.

### Changed

- The GitHub Action is named `Go benchmark regression check (benchwatch)`, a name that the GitHub Marketplace accepts: `benchwatch` is the login of a GitHub organization, so the Marketplace refused it. Workflows still use `malo-42/benchwatch@v1`.
- The README is written for the users of `bw`: a quick start for newcomers to Go benchmarks, the `PATH` of `go install` and how to read the report. What only contributors need moved to `CONTRIBUTING.md`.

### Fixed

- The links of the release notes to the files of the repository, like `docs/deploy.md`, pointed under the page of the release and gave a 404. `scripts/dist.sh` now links the files at the tag of the release.

## [1.0.1] - 2026-12-16

Fixes for the setup of a development machine and for the GitHub workflows, which could not publish 1.0.0. The code of `bw`, the API and the worker does not change.

### Fixed

- `make install` reads the SHA-256 of the Go archive from the JSON list of the Go releases (`go.dev/dl/?mode=json&include=all`). It asked go.dev for a `.sha256` file that it does not serve, so the check failed and Go was not installed.
- Under WSL, `make web`, `make web-check` and `make web-dev` stop at once and say how to fix it when the `node` or `npm` found in the `PATH` is the one of Windows: its `npm` ran the scripts in CMD.EXE, which cannot read the files of WSL. `make install` installs the Node.js of Fedora in that case, and `make web` installs the dependencies again when another `npm` installed them (`scripts/check-node.sh`).
- The CI and the Release workflow pull the images of Docker Hub (`golang`, `postgres`, BuildKit) from `mirror.gcr.io`, the copy that Google keeps of Docker Hub, with `scripts/pull-from-mirror.sh` and a mirror for BuildKit. Docker Hub refused the pulls of the GitHub runners (`unauthorized: incorrect username or password`), which failed the jobs Go, docker compose up and Image.
- The CI checks the known vulnerabilities with the Go version of `go.mod`: the action used the latest stable Go, and only warned that it ignored `go-version-file`.

## [1.0.0] - 2026-12-16

The first stable version. Besides `bw`, benchwatch is now a service: a GitHub App that measures each pull request in disposable containers, publishes a check run and a comment, and shows every benchmark and every run, live, on a dashboard. `docker compose up` starts it, with its health checks, metrics and profiles, and GitHub Actions checks every change.

### Added

- `docker compose up` (`make up`, `make down`) starts PostgreSQL, the API and the worker, from the images of the `Dockerfile`: distroless, the API as an unprivileged user, with health checks and graceful stops. The profile `https` adds Caddy with a certificate from Let's Encrypt, and the profile `monitoring` adds Prometheus with five alerts (`deploy/`). Settings come from `.env` (`.env.example`). See [docs/deploy.md](docs/deploy.md).
- The admin address of the API and the worker (`internal/admin`, `BENCHWATCH_ADMIN_ADDR`, `localhost:6060` and `localhost:6061` by default): Prometheus metrics, `pprof` profiles, `/healthz` and `/readyz`, never reachable by users. See [docs/operations.md](docs/operations.md).
- Metrics: the requests of the API by route and status code, their duration and the open event streams; the jobs of the worker by kind and outcome, their duration and the running ones; the queue by kind and state, and how long its oldest ready job has waited (`store.JobStats`).
- `-version` and `-healthcheck` on `cmd/api` and `cmd/worker`, which log their version, commit and Go version when they start. The worker is ready once Docker, the image and its directories are checked, while PostgreSQL and Docker answer (`sandbox.Ping`).
- `BENCHWATCH_SANDBOX_USER` and `sandbox.Spec.User`: the measured code never runs as root. A worker that runs as root, like its image, needs it, and gives this user the directories of the jobs and the cache. At startup, the worker checks with a container that Docker sees its directories at the same paths ([ADR 0006](docs/adr/0006-docker-de-l-hote.md)).
- GitHub Actions: `ci.yml` checks every push to `main` and every pull request (vet, golangci-lint, race tests against PostgreSQL, govulncheck, the dashboard, and the stack started with Docker Compose). `release.yml` publishes each tag: the images on ghcr.io for amd64 and arm64, and a GitHub release with the archives of `bw` for Linux and macOS, built by `scripts/dist.sh` (`make dist`). See [docs/release.md](docs/release.md).

- The dashboard ([docs/dashboard.md](docs/dashboard.md)), served by `cmd/api` on every path outside `/api`, `/auth` and `/webhooks`: the repositories of the user, a repository with its benchmarks, runs and settings, the history of a benchmark with a chart per unit, and a run with its verdicts, its live progress and the probable causes of each regression. TypeScript in `strict` mode built by Vite, with a client generated from `openapi.json`; its build, `web/dist`, is committed and embedded with `go:embed` (`web.Dist`), and sent with a strict `Content-Security-Policy`.
- `GET /api/runs/{id}/events`: the life of a run as server-sent events, the run at each change of status and the phases of the worker, starting with the current state. One PostgreSQL connection per API process listens on `run_events` and feeds every stream ([ADR 0005](docs/adr/0005-sse-et-front-sans-framework.md)); at most 1,000 streams per process.
- Migration 0005: a trigger announces each new run and each change of status on the channel `run_events`. `store.SendRunEvent`, `store.ParseRunEvent` and `Store.Listen`.
- `cmd/worker` announces its phases (fetching, compiling, each round of measurement, explaining) and, with `BENCHWATCH_PUBLIC_URL`, links each check run and the comment of a pull request to the run on the dashboard.
- Migration 0006: `runs.committed_at`, the committer date of the measured commit, read by the worker with git. `committed_at` in the `Point` and `Benchmark` of the API.
- `make web`, `make web-check` (run by `make test-all`) and `make web-dev`; `make install` installs Node.js 22.12 or newer.

- The GitHub App ([docs/github-app.md](docs/github-app.md)). `POST /webhooks/github` checks the HMAC signature of each delivery. It creates a run for each new commit of a pull request, measured against its merge base, and for each push to the default branch. It cancels the runs that a newer commit or the closing of the pull request made useless, and follows the installations of the App. A delivery sent again changes nothing.
- Pull requests from forks whose author is not an owner, a member or a collaborator wait until a maintainer with write access adds the label `benchwatch:run`.
- `cmd/worker` publishes a `benchwatch` check run for each run (queued, in progress, then success, failure on a regression, neutral when the code could not be measured, or cancelled) and a single comment per pull request, updated at each commit. A state already published is not sent again, and an advisory lock per pull request prevents duplicates. GitHub is only called from `publish` jobs, in a pool of their own ([ADR 0004](docs/adr/0004-github-par-les-jobs.md)).
- Sign-in with GitHub: `GET /auth/login` and `GET /auth/callback`, the OAuth web flow of the App with PKCE. The permissions of a user mirror their roles on GitHub at each sign-in. New error code `bad_gateway` (502).
- `internal/github`: App authentication (JWT, installation tokens cached until 5 minutes before they expire), `ParseWebhook` and `VerifySignature`, check runs, the permission of a collaborator, OAuth with PKCE, the user and their repositories.
- `cmd/worker` fetches private repositories with a read-only installation token limited to the repository, passed to git in an HTTP header.
- Migration 0004: the run statuses `waiting` and `cancelled`, and `github_checks`.
- `config`: the `BENCHWATCH_GITHUB_*` settings, all or none, with the private key inline or in a file.
- `cmd/api` and `internal/httpapi`: the REST API. Repositories the user can see, benchmarks with their latest medians and their history, runs with their verdicts, comparisons with their probable causes, `POST /api/repos/{id}/runs` to measure a commit, `PATCH /api/repos/{id}/settings` with a JSON merge patch, `/healthz` and `/readyz`. Built on `http.ServeMux` with its own middlewares: request IDs, request logs, panic recovery, rate limit per client, cross-origin protection, request timeouts and session cookies. One JSON error format with stable codes, cursor pagination, server timeouts and a graceful shutdown.
- `internal/httpapi/openapi.json`: the OpenAPI 3.1 description of the API, served at `/api/openapi.json` and checked against the routes and the responses by the tests.
- Migration 0003: `users`, `sessions` (hashed tokens) and `repository_access` (`read`, `write`, `admin`), and the queries of the API.
- `config.LoadAPI`: the configuration of the API, and `store.Unreachable`, which tells a database that cannot be reached from a failed query.
- `cmd/worker`: takes `measure` jobs from the queue, fetches the base and head commits in a container with network, then compiles, measures alternately, compares and explains in a container without network, and stores the samples, comparisons and findings in one transaction. Problems of the measured code fail the run with the compiler or test output; other problems are retried.
- `internal/queue`: a job queue in PostgreSQL (`jobs` table, `FOR UPDATE SKIP LOCKED`, `NOTIFY` on every ready job, retries with exponential backoff, permanent failures, heartbeats and requeuing of stale jobs) and `Pool`, a worker pool with a graceful shutdown that gives running jobs back to the queue.
- `internal/config`: the configuration of the worker from environment variables, every invalid value reported at once.
- `make install` (`scripts/install.sh`): installs Go, golangci-lint, sqlc and Docker on Fedora, WSL 2 included, idempotently.
- `make test-all`: starts PostgreSQL, then runs vet, lint and every test, database and Docker tests included.
- `internal/store/storetest`: a temporary database per test, migrated and dropped at the end.
- `internal/store`: access to PostgreSQL with pgx and a connection pool, the data model (`repositories`, `runs`, `samples`, `comparisons`, `findings`) with its constraints, queries generated by sqlc, `Tx` and `InTx` transactions, and repository `Settings`.
- `migrations/` and `store.Migrate`: numbered SQL migrations embedded in the binaries, each in its own transaction, serialized by an advisory lock, and refused when the database is newer than the binary.
- `docker-compose.yml` with PostgreSQL 18, and the `make db`, `make test-db` and `make sqlc` targets.
- `internal/sandbox`: runs a command in a disposable Docker container (`Docker.Exec`, with the signature of `bench.Exec`): no network unless asked, read-only root filesystem, no Linux capabilities, `no-new-privileges`, memory without swap, bounded processes, optional fixed CPUs, and the current user. The container is always removed, even on cancellation, and `Prune` removes the ones a killed process left behind.
- `sandbox.CPUCount` and `sandbox.GoEnv`, the CPU count of a `--cpuset-cpus` list and the Go environment of the online and offline phases.

### Changed

- The project builds with Go 1.27.5 (`toolchain` in `go.mod`, the `Dockerfile`, `make install`), and the measurements run in `golang:1.27.5` by default.
- The history of a benchmark has one point per commit, its latest measurement, in the order of the commits instead of the order of the measurements, and the latest measurement of a benchmark is the one of the most recent commit. A commit of the default branch is measured twice, as the head of its push and as the base of the next one, and a base is recorded after its head: the history went back and forth.
- `cmd/worker` fetches with a treeless partial clone (`--filter=tree:0`) instead of `--depth=1`, which is enough to find the merge base; the files come on demand.
- A run requested with `POST /api/repos/{id}/runs` also publishes its check run.
- `internal/github`: the REST client moves to `client.go`, with `APIError`.
- `internal/bench`: `Runner` runs `go` and the test binaries through an injectable `ExecFunc`, so the same code runs on the host for `bw` and in a container for the worker. The package functions keep their behavior.
- `internal/explain`: `Regressions` finds the probable causes of every regression of a comparison; `bw compare` and the worker share it.
- `make test-db` also runs the tests of `internal/queue`, `internal/httpapi`, `cmd/worker` and `cmd/api`.
- The kind and the payload of measure jobs move to `internal/queue` (`queue.KindMeasure`, `queue.MeasurePayload`), shared by the API and the worker.
- `store.Settings.Validate` refuses a package pattern that starts with `-` or contains spaces.

### Security

- Go 1.27.5 fixes six vulnerabilities of the standard library that reach benchwatch, in `net/http`, `mime/multipart` and `encoding/json/v2` (GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051, GO-2026-7052).
- OpenTelemetry 1.48.0, a dependency of the Docker client, fixes GO-2026-6974. `govulncheck` finds no vulnerability.

## [0.2.0] - 2026-12-16

### Added

- `bw compare` explains each regression: up to three probable causes, from the compiler decisions that changed and the functions whose profile share grew (`-why`, on by default).
- Guards in `bw compare`: modified benchmarks get the verdict `modified`, changed functions that no benchmark reaches are listed as uncovered, and "Nothing to measure" is reported instead of an empty table.
- `bw compare pr:N` fetches pull request N from `origin` and compares it with its merge base on the default branch.
- `bw compare -markdown` and `bw comment -file <report.md>`, which creates or updates a single comment on the pull request from GitHub Actions.
- `action.yml`: a composite GitHub Action that runs `bw compare` on each pull request and publishes the report, without any server.
- `internal/explain`: `PackageSources`, `ChangedFuncs`, `SameTree`, `SameOutside`, `Reach` (static call graph with `golang.org/x/tools`) and the explanation engine `Explain`.
- `internal/github`: a minimal REST client with `UpsertComment`.
- `bw profile -bench <name> [base] [head]`: compares the CPU and allocation profiles of one benchmark between two versions.
- `internal/explain`: `BenchPattern`, `RunProfile`, `LoadProfile` (flat and cum shares per function) and `DiffShares`, based on `github.com/google/pprof/profile`.
- `bw compiler [base] [head]`: shows the escape analysis and inlining decisions that changed between two versions, as a table or JSON.
- `internal/explain`: `CompilerLog` and `ReadDecisions` read the JSON log of the compiler (`-gcflags=-json`), `Funcs` attaches each decision to its function with `go/ast`, and `DiffBy`, a generic multiset diff, powers `DiffDecisions`.

### Changed

- The summary line of `bw compare` ends with `· modified N`, and a JSON report may contain `why`, `uncovered` and `nothing_to_measure`.

### Fixed

- `bw` stops and removes its temporary versions when its output pipe is closed (`bw compare 2>&1 | head -1`), and ends quietly when stdout is closed (`bw compare | head -3`).

## [0.1.0] - 2026-12-16

### Added

- `bw compare [base] [head]`: compares the benchmarks of two versions of the code (commits, branches, tags, `A...B` merge bases, or the current files with `.`), measured alternately, with a table or JSON report and meaningful exit codes.
- `bw version`.
- `internal/workspace`: parses version specs, resolves them with Git, extracts them with `git worktree` or a copy of the working tree, and always cleans up.
- `internal/bench`: `ListPackages`, `Alternate` (base and head runs interleaved to cancel drift) and `CompareResults` (one verdict per package, benchmark and unit).
- `internal/bench`: `Compile` builds a test binary once with `go test -c`; `Run` runs it with a timeout, kills the whole process group on cancellation and parses its results.
- `internal/bench`: parse `go test -bench` output into typed results, and group them into one series per benchmark.
- `internal/stats`: median, exact confidence interval of the median, exact Mann-Whitney U test with ties, and `Compare`, formatted like `benchstat`.

[Unreleased]: https://github.com/malo-42/benchwatch/compare/v1.0.2...HEAD
[1.0.2]: https://github.com/malo-42/benchwatch/compare/v1.0.1...v1.0.2
[1.0.1]: https://github.com/malo-42/benchwatch/compare/v1.0.0...v1.0.1
[1.0.0]: https://github.com/malo-42/benchwatch/compare/v0.2.0...v1.0.0
[0.2.0]: https://github.com/malo-42/benchwatch/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/malo-42/benchwatch/releases/tag/v0.1.0

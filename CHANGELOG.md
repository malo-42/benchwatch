# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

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

- The history of a benchmark has one point per commit, its latest measurement, in the order of the commits instead of the order of the measurements, and the latest measurement of a benchmark is the one of the most recent commit. A commit of the default branch is measured twice, as the head of its push and as the base of the next one, and a base is recorded after its head: the history went back and forth.
- `cmd/worker` fetches with a treeless partial clone (`--filter=tree:0`) instead of `--depth=1`, which is enough to find the merge base; the files come on demand.
- A run requested with `POST /api/repos/{id}/runs` also publishes its check run.
- `internal/github`: the REST client moves to `client.go`, with `APIError`.
- `internal/bench`: `Runner` runs `go` and the test binaries through an injectable `ExecFunc`, so the same code runs on the host for `bw` and in a container for the worker. The package functions keep their behavior.
- `internal/explain`: `Regressions` finds the probable causes of every regression of a comparison; `bw compare` and the worker share it.
- `make test-db` also runs the tests of `internal/queue`, `internal/httpapi`, `cmd/worker` and `cmd/api`.
- The kind and the payload of measure jobs move to `internal/queue` (`queue.KindMeasure`, `queue.MeasurePayload`), shared by the API and the worker.
- `store.Settings.Validate` refuses a package pattern that starts with `-` or contains spaces.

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

[Unreleased]: https://github.com/malo-42/benchwatch/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/malo-42/benchwatch/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/malo-42/benchwatch/releases/tag/v0.1.0

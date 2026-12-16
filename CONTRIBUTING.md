# Contributing to benchwatch

Thanks for your interest. Bug reports, ideas and pull requests are welcome. This guide explains how benchwatch is built, how to set up a machine and run the checks, and the conventions of the project. To use benchwatch, the [README](README.md) is enough.

- [Report a bug](#report-a-bug)
- [Set up your machine](#set-up-your-machine)
- [Run the checks](#run-the-checks)
- [How benchwatch works](#how-benchwatch-works)
- [Make a change](#make-a-change)
- [Releases](#releases)

## Report a bug

Open an issue with:

- the output of `bw version`, and of `go version`;
- the command you ran and its full output, or the run of the dashboard;
- if you can, a small repository or a commit range that shows the problem.

Benchmarks are noisy by nature. If `bw` reports a regression that you think is wrong, run it again with `-count 20` and say whether the verdict changes.

## Set up your machine

On Fedora, natively or under WSL 2, two commands set up everything and check it:

```sh
make install    # Go, golangci-lint, sqlc, Node.js and Docker, only what is missing
make test-all   # starts PostgreSQL, then go vet, golangci-lint, the dashboard checks and every test
```

`make install` runs [scripts/install.sh](scripts/install.sh). It asks for your password through `sudo` when it installs a package, can be run again at any time, and ends with what is left to do, if anything: open a new terminal for the `PATH`, log in again for the `docker` group, or restart WSL once so that systemd starts Docker (`wsl --shutdown` in PowerShell). `DRY_RUN=1 make install` shows what it would do without changing anything, `INSTALL_DOCKER=0` leaves Docker alone and `INSTALL_NODE=0` leaves Node.js alone. On a machine without `make`, run `sudo dnf install -y make` first, or run `bash scripts/install.sh` directly.

On another system, install by hand Go (see `go.mod`), Git, `make`, gcc, [golangci-lint](https://golangci-lint.run/) v2.16, [sqlc](https://sqlc.dev) v1.31, Node.js 22.12 or newer with npm, and Docker with the Compose plugin.

Node.js only builds and checks the dashboard: its build is committed in `web/dist`, so `go build` and `go install` need Go alone. Under WSL, it must be the Node.js of Linux: `make install` and `make web` refuse the `npm` of Windows that the `PATH` of WSL also holds ([dashboard.md](docs/dashboard.md#working-on-it)).

## Run the checks

| Target | What it does |
| --- | --- |
| `make check` | `go vet`, `golangci-lint` and `go test -race`, without PostgreSQL: the database tests are skipped |
| `make test-all` | `make db`, then `go vet`, `golangci-lint`, `make web-check` and `go test -race -count=1` on every package, database and Docker tests included (about 3 minutes) |
| `make db` | starts PostgreSQL 18 with Docker Compose on `localhost:5432` |
| `make test-db` | only the tests that need PostgreSQL (`internal/store`, `internal/queue`, `internal/httpapi`, `cmd/worker`, `cmd/api`) |
| `make fmt` | formats the code (`gofmt`, `goimports`) |
| `make sqlc` | regenerates the query code after a change in `internal/store/queries` ([docs/database.md](docs/database.md)) |
| `make web` | builds the dashboard into `web/dist`, after regenerating its API client from `openapi.json` |
| `make web-check` | `make web`, then the type check and the tests of the dashboard; fails if `web/dist` or the client changed and are not committed |
| `make web-dev` | serves the dashboard with live reload on `localhost:5173`, in front of the API on `localhost:8080` |
| `make up`, `make down` | builds and starts the whole service with Docker Compose, then stops it ([docs/deploy.md](docs/deploy.md)) |
| `make images` | builds the images of the API and the worker |
| `make dist` | builds the archives of `bw` and the notes of a release into `dist/` ([docs/release.md](docs/release.md)) |
| `make help` | lists every target |

GitHub Actions runs the same checks on every pull request, plus `govulncheck` and the whole service started with `docker compose up` ([.github/workflows/ci.yml](.github/workflows/ci.yml)). It pulls the images of Docker Hub from `mirror.gcr.io`, which does not refuse the runners the way Docker Hub can ([scripts/pull-from-mirror.sh](scripts/pull-from-mirror.sh)).

Tests that run `go`, `git` or Docker are skipped with `go test -short`. The Docker tests run when a daemon is reachable and are skipped otherwise; the first run pulls `golang:1.27.5`, which takes a while. Like a worker that starts, they remove every container of benchwatch on the machine: a job that the service of `make up` runs meanwhile is cut, then retried.

To run the worker on your machine and give it a job, see [docs/worker.md](docs/worker.md#try-it); to run the API and query it, see [docs/api.md](docs/api.md#running-it).

To also run the benchmarks of a real project, point `BW_REAL_MODULE` at a clone:

```sh
git clone https://github.com/google/uuid /tmp/uuid
BW_REAL_MODULE=/tmp/uuid go test -run '^TestRealProject$' -v ./internal/bench/
```

## How benchwatch works

benchwatch has two halves that share their packages:

- **`bw`** (`cmd/bw`), the command line tool. It runs on your machine or in GitHub Actions, with Go and Git only: it extracts two versions of the code, measures their benchmarks alternately, compares them with a statistical test, and looks for the probable causes of each regression.
- **The service**, for those who host benchwatch as a GitHub App. `cmd/api` receives the webhooks of GitHub and serves the REST API and the dashboard; `cmd/worker` measures each pull request in Docker containers without network and publishes the results on GitHub. They only talk to each other through PostgreSQL.

| Package | Role |
| --- | --- |
| `internal/workspace` | Resolves versions with Git and extracts them into temporary directories. |
| `internal/bench` | Compiles test binaries once (`go test -c`), runs base and head alternately with a guaranteed timeout, parses the results and computes verdicts. |
| `internal/explain` | Reads the escape analysis and inlining decisions of the compiler, CPU and memory profiles and the static call graph, finds what changed and ranks the probable causes. |
| `internal/stats` | Medians, exact confidence intervals and an exact Mann-Whitney U test. Results match `benchstat` digit for digit. |
| `internal/github` | The GitHub REST client: the single benchwatch comment of a pull request, App authentication (JWT, installation tokens), signed webhooks, check runs, and sign-in with OAuth and PKCE. |
| `internal/store` | Access to PostgreSQL with pgx: migrations embedded in the binaries, queries generated by sqlc, transactions. Used by the API and the worker, never by `bw`. |
| `internal/sandbox` | Runs a command in a disposable Docker container with no network, a read-only filesystem, no capabilities and bounded CPU, memory and processes, and always removes it. Used by the worker, never by `bw`. |
| `internal/queue` | The job queue in PostgreSQL (`FOR UPDATE SKIP LOCKED`, `LISTEN/NOTIFY`, retries with backoff, heartbeats) and the worker pool with its graceful shutdown. |
| `internal/config` | Loads and validates the configuration of the servers from environment variables. |
| `cmd/worker` | Takes `measure` jobs: fetches both commits, measures them alternately in containers without network, compares, explains and stores the results. Then publishes them on GitHub through `publish` jobs. |
| `internal/httpapi`, `cmd/api` | The REST API on the router of the standard library, with its own middlewares (request IDs, logs, panic recovery, rate limit, cross-origin protection, timeouts, sessions), a single error format, cursor pagination and an OpenAPI 3.1 description. It also receives the webhooks of the GitHub App, signs users in with GitHub, streams the life of each run as server-sent events, and serves the dashboard. |
| `web` | The dashboard: TypeScript in `strict` mode built by Vite, with a client generated from the OpenAPI description, embedded in `cmd/api` with `go:embed`. |
| `internal/admin` | The private address of the API and the worker: Prometheus metrics, `pprof` profiles and health checks. |

Start with [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and the [design decisions](docs/adr). Then each part has its page: [statistics](docs/statistics.md), [running benchmarks](docs/running-benchmarks.md), [compiler decisions](docs/compiler-decisions.md), [profiles](docs/profiles.md), [explanations](docs/explanations.md), [the GitHub Action](docs/github-action.md), [the sandbox](docs/sandbox.md), [the database](docs/database.md), [the worker](docs/worker.md), [the API](docs/api.md), [the GitHub App](docs/github-app.md), [the dashboard](docs/dashboard.md), [deployment](docs/deploy.md), [operations](docs/operations.md) and [releases](docs/release.md).

## Make a change

1. **Talk first about big changes.** For a new feature or a change of behavior, open an issue before the code, so that we agree on the design. Small fixes can go straight to a pull request.
2. **One branch per topic**, named `type/short-name`, like `feat/compare-json-output` or `fix/install-go-checksum`. The type is the one of its main commit (see below).
3. **Commits follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/)**: `type(scope): summary`, in English, in the imperative mood, without a final period. The scope is optional. The body says why, wrapped at 72 columns. The types of the project:

   | Type | For |
   | --- | --- |
   | `feat` | a new feature for users |
   | `fix` | a bug fix |
   | `docs` | documentation only |
   | `test` | tests only |
   | `refactor` | code that changes no behavior |
   | `build` | the build, the dependencies, the images, `make` |
   | `ci` | the GitHub workflows |
   | `chore` | the rest, like a release (`chore(release): 1.1.0`) |

   Examples from the history: `feat(stats): add median and exact confidence interval`, `fix(install): read the checksum of Go from the release list of go.dev`, `ci: pull the images of Docker Hub from mirror.gcr.io`.
4. **Test what you change.** Table-driven tests with subtests are the default, `httptest` for HTTP, a real PostgreSQL for the store and the queue (`make test-db`). A bug fix comes with the test that would have caught it.
5. **Keep the generated files in step.** After a change in `internal/store/queries` or `migrations`, run `make sqlc`. After a change in `internal/httpapi/openapi.json` or `web/src`, run `make web`. Commit what they generate: the CI fails otherwise.
6. **Update the docs and the changelog.** The page of `docs/` that describes the part you change, the README if users see the change, and an entry in the `[Unreleased]` section of [CHANGELOG.md](CHANGELOG.md), under `Added`, `Changed`, `Fixed`, `Removed` or `Security` ([Keep a Changelog](https://keepachangelog.com/en/1.1.0/)).
7. **Run `make test-all`** before you push, then open the pull request. Its description says what changes and why, and how you checked it. The CI must be green before the merge.

Code, comments, docs and commits are in English. Errors are wrapped with `%w` and never ignored, logs go through `log/slog`, and `golangci-lint` has the last word on style.

## Releases

Maintainers publish a version by tagging `main`: see [docs/release.md](docs/release.md).

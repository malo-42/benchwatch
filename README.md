# benchwatch

[![CI](https://github.com/malo-42/benchwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/malo-42/benchwatch/actions/workflows/ci.yml)

Continuous benchmarking for Go: catch performance regressions in every pull request and explain why a function got slower.

> **Status:** version 1.0. `bw` works on any Go repository with benchmarks, on your machine or in GitHub Actions. The service, a GitHub App that measures each pull request in containers, with its dashboard, starts with `docker compose up`.

## Why

A performance regression almost never shows up in code review. A `string` conversion inside a loop, or a closure that makes a variable escape to the heap, is invisible when reading a diff. It is usually discovered weeks later, in production.

benchwatch runs the benchmarks of both versions, decides with a real statistical test whether they differ, and points at the probable cause.

## Install

```sh
go install github.com/malo-42/benchwatch/cmd/bw@latest
```

Requirements: Go and Git in your `PATH`. No configuration, no server. You can also download `bw` for Linux or macOS from the [releases](https://github.com/malo-42/benchwatch/releases).

## Usage

Run `bw compare` from anywhere inside a Go module that lives in a Git repository. The verdict comes first, then the evidence:

```console
$ bw compare
bw: base HEAD (bc3134c), head . (working tree)
bw: 1 package(s) compiled, 10 alternating rounds
bw: round 1/10
…
VERDICT     PACKAGE  BENCHMARK  UNIT       BASE        HEAD        DELTA     P
regression  kv       ParseKV-4  ns/op      251.8 ± 5%  365.4 ± 5%  +45.07%   0.000
regression  kv       ParseKV-4  B/op       400 ± 0%    528 ± 0%    +32.00%   0.000
regression  kv       ParseKV-4  allocs/op  3 ± 0%      7 ± 0%      +133.33%  0.000
~           kv       Join-4     ns/op      32.94 ± 4%  33.59 ± 4%  ~         0.218
~           kv       Join-4     B/op       8 ± 0%      8 ± 0%      ~         1.000
~           kv       Join-4     allocs/op  1 ± 0%      1 ± 0%      ~         1.000

regressions 3 · improvements 0 · negligible 0 · unchanged 3 · uncertain 0 · modified 0

Probable causes · kv ParseKV-4 (ns/op)
  1. profile · 26% in strings.SplitN (0% before)
  2. profile · 36% in strings.genSplit (20% before)
…
```

| Command | Compares |
| --- | --- |
| `bw compare` | the last commit (`HEAD`) with the current files, uncommitted and untracked changes included |
| `bw compare main` | `main` with the current files |
| `bw compare v1.2.0 HEAD` | two given versions (commits, branches, tags, `HEAD~3`…) |
| `bw compare main...my-branch` | the merge base of `my-branch` and `main` with `my-branch`, like a GitHub pull request |
| `bw compare pr:123` | the base of pull request 123 with its latest commit (fetched from `origin`) |

Each version is extracted into a temporary directory (`git worktree` for a commit, a copy for the current files). Your working directory is never modified, and temporary directories are always removed, even on error or Ctrl+C.

### Probable causes

For each regression, `bw compare` looks for its probable causes: the escape analysis and inlining decisions of the compiler that changed in the package, and the functions whose share of the CPU time or of the allocations grew in the profile of the benchmark. It keeps the three strongest, and always shows the evidence:

```console
$ bw compare -bench Total
…
Probable causes · panier Total-4 (ns/op)
  1. compiler · panier.go:9 · Total is no longer inlined (function too complex: cost 92 exceeds budget 80)
  2. compiler · panier.go:13 · Total: l.Qte escapes to heap
```

These are probable causes, not proofs. `-why=false` skips this step. See [docs/explanations.md](docs/explanations.md) for the rules.

### Guards

Before compiling anything, `bw compare` reads what changed between the two versions, package by package:

- **Modified benchmark.** If the code of a benchmark function, or the `testdata` directory of its package, changed, its rows get the verdict `modified` (note: "benchmark modified, comparison not reliable") instead of a misleading result.
- **Uncovered code.** Changed functions that no benchmark reaches, according to the static call graph of the package, are listed: `Changed code not covered (approximation): panier.Export`.
- **Nothing to measure.** When no benchmark is concerned by the changes, `bw` says so, compiles nothing and exits with `0`:

```console
$ bw compare
Nothing to measure: no benchmark reaches the changed code.
Changed code not covered (approximation): panier.Export
```

### Compiler decisions and profiles

`bw compiler [base] [head]` takes the same versions and shows the compiler decisions (escape analysis, inlining) that changed between them:

```console
$ bw compiler
-  panier.go:7   Total  inline    cost 20
+  panier.go:9   Total  noinline  function too complex: cost 92 exceeds budget 80
+  panier.go:13  Total  escape    l.Qte escapes to heap

3 decision(s) changed
```

`bw profile -bench <name> [base] [head]` profiles one benchmark in both versions and shows which functions take a larger share of the CPU time and of the allocations:

```console
$ bw profile -bench ParseKV
…
allocated objects · own share of each function
FUNCTION                BASE    HEAD    DELTA
strings.genSplit        33.3 %  71.4 %  +38.1 pts
example.com/kv.ParseKV  66.7 %  28.6 %  -38.1 pts
```

### Options of `bw compare`

| Option | Default | Meaning |
| --- | --- | --- |
| `-count` | `10` | alternating rounds (base, head, base, head…), between 4 and 20 |
| `-bench` | `.` | regular expression selecting the benchmarks |
| `-benchtime` | Go's default | run time of each benchmark, like `1s` or `100x` |
| `-cpu` | unset | `GOMAXPROCS` and `-test.cpu` |
| `-pkg` | `./...` | packages, relative to the current directory |
| `-alpha` | `0.05` | significance level of the Mann-Whitney test |
| `-threshold` | `5` | minimum change, in %, to report a regression or an improvement |
| `-timeout` | `10m` | timeout of each benchmark run |
| `-why` | `true` | look for the probable causes of regressions |
| `-json` | `false` | write the report as JSON |
| `-markdown` | `false` | write the report as Markdown, for a pull request comment |

Verdicts: `regression` and `improvement` are significant changes of at least the threshold, `negligible` is significant but smaller, `~` is not significant, `?` could not be tested (see the `note` field in JSON), and `modified` means the benchmark itself changed.

Exit codes: `0` no regression, `1` at least one regression (handy to fail a CI job), `2` invalid usage or error, `130` interrupted.

## GitHub Action

`bw` also runs in the CI of any Go repository and publishes its report as a pull request comment, updated at each push. There is no server to host. Add this workflow as `.github/workflows/benchwatch.yml`:

```yaml
name: benchwatch
on: pull_request
permissions:
  contents: read
  pull-requests: write
jobs:
  bench:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
        with:
          fetch-depth: 0
      - uses: actions/setup-go@v7
        with:
          go-version-file: go.mod
      - uses: malo-42/benchwatch@v1.0.0
```

| Input | Default | Meaning |
| --- | --- | --- |
| `count` | `"10"` | passed to `-count` |
| `args` | `""` | extra options of `bw compare`, split on spaces (no quotes), like `-bench Parse -pkg ./internal/...` |
| `token` | `${{ github.token }}` | the token that publishes the comment |

The job fails when a regression is found, even if the comment could not be published. The report is also written to the job summary. CI machines are noisy: the report says so and advises trusting `allocs/op` first, because it depends almost only on the code. More details in [docs/github-action.md](docs/github-action.md).

## GitHub App

If you host benchwatch, install it as a GitHub App instead: every pull request is measured on your machine, against its merge base, in containers without network, with no workflow to add. Each commit gets a `benchwatch` check run, green or red, and the pull request gets a single comment that is updated at each commit. Pull requests from forks wait until a maintainer adds the label `benchwatch:run`. Users sign in with GitHub and get, on each repository, the role they have there. To create the App and configure benchwatch, see [docs/github-app.md](docs/github-app.md).

## Dashboard

The API serves a dashboard: the history of each benchmark, commit after commit, and each run with its verdicts, live while it is measured, and the probable causes of each regression. Sign in with GitHub, and you see the repositories you can see there. See [docs/dashboard.md](docs/dashboard.md).

![A run of a pull request in the dashboard](docs/images/dashboard-run.png)

## Run the service

On a Linux machine with Docker, three commands start PostgreSQL, the API with its dashboard, and the worker:

```sh
git clone https://github.com/malo-42/benchwatch && cd benchwatch
cp .env.example .env   # set POSTGRES_PASSWORD
make up                # docker compose up -d --build --wait
```

Then open <http://localhost:8080>. Two profiles add HTTPS with Caddy and Let's Encrypt, and monitoring with Prometheus. [docs/deploy.md](docs/deploy.md) covers a public server, upgrades and backups, [docs/operations.md](docs/operations.md) the metrics, alerts, profiles and logs, and [docs/release.md](docs/release.md) how a version is published.

## How it works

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

More details: [docs/statistics.md](docs/statistics.md), [docs/running-benchmarks.md](docs/running-benchmarks.md), [docs/compiler-decisions.md](docs/compiler-decisions.md), [docs/profiles.md](docs/profiles.md), [docs/explanations.md](docs/explanations.md), [docs/github-action.md](docs/github-action.md), [docs/sandbox.md](docs/sandbox.md), [docs/database.md](docs/database.md), [docs/worker.md](docs/worker.md), [docs/api.md](docs/api.md), [docs/github-app.md](docs/github-app.md), [docs/dashboard.md](docs/dashboard.md), [docs/deploy.md](docs/deploy.md), [docs/operations.md](docs/operations.md), [docs/release.md](docs/release.md), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and the [design decisions](docs/adr).

## Development

On Fedora, natively or under WSL 2, two commands set up everything and check it:

```sh
make install    # Go, golangci-lint, sqlc, Node.js and Docker, only what is missing
make test-all   # starts PostgreSQL, then go vet, golangci-lint, the dashboard checks and every test
```

`make install` runs [scripts/install.sh](scripts/install.sh). It asks for your password through `sudo` when it installs a package, can be run again at any time, and ends with what is left to do, if anything: open a new terminal for the `PATH`, log in again for the `docker` group, or restart WSL once so that systemd starts Docker (`wsl --shutdown` in PowerShell). `DRY_RUN=1 make install` shows what it would do without changing anything, `INSTALL_DOCKER=0` leaves Docker alone and `INSTALL_NODE=0` leaves Node.js alone. On a machine without `make`, run `sudo dnf install -y make` first, or run `bash scripts/install.sh` directly. On another system, install by hand Go (see `go.mod`), Git, `make`, gcc, [golangci-lint](https://golangci-lint.run/) v2.16, [sqlc](https://sqlc.dev) v1.31, Node.js 22.12 or newer with npm, and Docker with the Compose plugin. Node.js only builds and checks the dashboard: its build is committed in `web/dist`, so `go build` and `go install` need Go alone. Under WSL, it must be the Node.js of Linux: `make install` and `make web` refuse the `npm` of Windows that the `PATH` of WSL also holds ([dashboard.md](docs/dashboard.md#working-on-it)).

| Target | What it does |
| --- | --- |
| `make check` | `go vet`, `golangci-lint` and `go test -race`, without PostgreSQL: the database tests are skipped |
| `make test-all` | `make db`, then `go vet`, `golangci-lint`, `make web-check` and `go test -race -count=1` on every package, database and Docker tests included (about 3 minutes) |
| `make db` | starts PostgreSQL 18 with Docker Compose on `localhost:5432` |
| `make test-db` | only the tests that need PostgreSQL (`internal/store`, `internal/queue`, `internal/httpapi`, `cmd/worker`, `cmd/api`) |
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

## License

MIT, see [LICENSE](LICENSE).

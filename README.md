# benchwatch

Continuous benchmarking for Go: catch performance regressions in every pull request and explain why a function got slower.

> **Status:** `bw` v0.1 works on any Go repository with benchmarks. The explanation engine and the hosted service are in progress.

## Why

A performance regression almost never shows up in code review. A `string` conversion inside a loop, or a closure that makes a variable escape to the heap, is invisible when reading a diff. It is usually discovered weeks later, in production.

benchwatch runs the benchmarks of both versions, decides with a real statistical test whether they differ, and points at the probable cause.

## Install

```sh
go install github.com/malo-42/benchwatch/cmd/bw@latest
```

Requirements: Go and Git in your `PATH`. No configuration, no server.

## Usage

Run `bw compare` from anywhere inside a Go module that lives in a Git repository:

```console
$ bw compare
bw: base HEAD (bc3134c), head . (working tree)
bw: 1 package(s) compiled, 10 alternating rounds
bw: round 1/10
…
VERDICT     PACKAGE  BENCHMARK  UNIT       BASE        HEAD        DELTA     P
regression  kv       ParseKV-4  ns/op      448.9 ± 8%  645.8 ± 5%  +43.85%   0.000
regression  kv       ParseKV-4  B/op       464 ± 0%    720 ± 0%    +55.17%   0.000
regression  kv       ParseKV-4  allocs/op  3 ± 0%      11 ± 0%     +266.67%  0.000
~           kv       Join-4     ns/op      85.47 ± 8%  87.48 ± 6%  ~         0.280
~           kv       Join-4     B/op       56 ± 0%     56 ± 0%     ~         1.000
~           kv       Join-4     allocs/op  3 ± 0%      3 ± 0%      ~         1.000

regressions 3 · improvements 0 · negligible 0 · unchanged 3 · uncertain 0
```

| Command | Compares |
| --- | --- |
| `bw compare` | the last commit (`HEAD`) with the current files, uncommitted and untracked changes included |
| `bw compare main` | `main` with the current files |
| `bw compare v1.2.0 HEAD` | two given versions (commits, branches, tags, `HEAD~3`…) |
| `bw compare main...my-branch` | the merge base of `my-branch` and `main` with `my-branch`, like a GitHub pull request |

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

Each version is extracted into a temporary directory (`git worktree` for a commit, a copy for the current files). Your working directory is never modified, and temporary directories are always removed, even on error or Ctrl+C.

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
| `-json` | `false` | write the report as JSON |

Verdicts: `regression` and `improvement` are significant changes of at least the threshold, `negligible` is significant but smaller, `~` is not significant, `?` could not be tested (see the `note` field in JSON).

Exit codes: `0` no regression, `1` at least one regression (handy to fail a CI job), `2` invalid usage or error, `130` interrupted.

## How it works

| Package | Role |
| --- | --- |
| `internal/workspace` | Resolves versions with Git and extracts them into temporary directories. |
| `internal/bench` | Compiles test binaries once (`go test -c`), runs base and head alternately with a guaranteed timeout, parses the results and computes verdicts. |
| `internal/explain` | Reads the escape analysis and inlining decisions of the compiler, and CPU and memory profiles, and finds what changed. |
| `internal/stats` | Medians, exact confidence intervals and an exact Mann-Whitney U test. Results match `benchstat` digit for digit. |

More details: [docs/statistics.md](docs/statistics.md), [docs/running-benchmarks.md](docs/running-benchmarks.md), [docs/compiler-decisions.md](docs/compiler-decisions.md), [docs/profiles.md](docs/profiles.md), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and the [design decisions](docs/adr).

## Development

Requirements: Go (see `go.mod`), Git, `make`, and [golangci-lint](https://golangci-lint.run/) v2.

```sh
make help    # list targets
make check   # go vet, golangci-lint and go test -race
```

Tests that run `go` or `git` are skipped with `go test -short`. To also run the benchmarks of a real project, point `BW_REAL_MODULE` at a clone:

```sh
git clone https://github.com/google/uuid /tmp/uuid
BW_REAL_MODULE=/tmp/uuid go test -run '^TestRealProject$' -v ./internal/bench/
```

## License

MIT, see [LICENSE](LICENSE).

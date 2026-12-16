# benchwatch

Continuous benchmarking for Go: catch performance regressions in every pull request and explain why a function got slower.

> **Status:** in progress. The building blocks of the `bw` CLI are being written; see [What works today](#what-works-today).

## Why

A performance regression almost never shows up in code review. A `string` conversion inside a loop, or a closure that makes a variable escape to the heap, is invisible when reading a diff. It is usually discovered weeks later, in production.

benchwatch runs the benchmarks of both versions, decides with a real statistical test whether they differ, and points at the probable cause.

## What works today

| Package | What it does |
| --- | --- |
| `internal/bench` | Compiles test binaries once (`go test -c`), runs them with a guaranteed timeout, parses `go test -bench` output into typed results and groups them into series per benchmark. |
| `internal/stats` | Summarizes a series by its median and an exact confidence interval, and compares two series with an exact Mann-Whitney U test. Results match `benchstat` digit for digit. |

See [docs/statistics.md](docs/statistics.md) for how a regression is decided, and [docs/running-benchmarks.md](docs/running-benchmarks.md) for how benchmarks are run.

## Development

Requirements: Go (see `go.mod`), `make`, and [golangci-lint](https://golangci-lint.run/) v2.

```sh
make help    # list targets
make check   # go vet, golangci-lint and go test -race
```

Tests that run the `go` command are skipped with `go test -short`. To also run the benchmarks of a real project, point `BW_REAL_MODULE` at a clone:

```sh
git clone https://github.com/google/uuid /tmp/uuid
BW_REAL_MODULE=/tmp/uuid go test -run '^TestRealProject$' -v ./internal/bench/
```

Architecture and design decisions live in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) and [docs/adr](docs/adr).

## License

MIT, see [LICENSE](LICENSE).

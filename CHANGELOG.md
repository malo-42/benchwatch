# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `bw profile -bench <name> [base] [head]`: compares the CPU and allocation profiles of one benchmark between two versions.
- `internal/explain`: `BenchPattern`, `RunProfile`, `LoadProfile` (flat and cum shares per function) and `DiffShares`, based on `github.com/google/pprof/profile`.
- `bw compiler [base] [head]`: shows the escape analysis and inlining decisions that changed between two versions, as a table or JSON.
- `internal/explain`: `CompilerLog` and `ReadDecisions` read the JSON log of the compiler (`-gcflags=-json`), `Funcs` attaches each decision to its function with `go/ast`, and `DiffBy`, a generic multiset diff, powers `DiffDecisions`.

## [0.1.0] - 2026-12-16

### Added

- `bw compare [base] [head]`: compares the benchmarks of two versions of the code (commits, branches, tags, `A...B` merge bases, or the current files with `.`), measured alternately, with a table or JSON report and meaningful exit codes.
- `bw version`.
- `internal/workspace`: parses version specs, resolves them with Git, extracts them with `git worktree` or a copy of the working tree, and always cleans up.
- `internal/bench`: `ListPackages`, `Alternate` (base and head runs interleaved to cancel drift) and `CompareResults` (one verdict per package, benchmark and unit).
- `internal/bench`: `Compile` builds a test binary once with `go test -c`; `Run` runs it with a timeout, kills the whole process group on cancellation and parses its results.
- `internal/bench`: parse `go test -bench` output into typed results, and group them into one series per benchmark.
- `internal/stats`: median, exact confidence interval of the median, exact Mann-Whitney U test with ties, and `Compare`, formatted like `benchstat`.

[Unreleased]: https://github.com/malo-42/benchwatch/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/malo-42/benchwatch/releases/tag/v0.1.0

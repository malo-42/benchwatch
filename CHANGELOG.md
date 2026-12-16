# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `internal/sandbox`: runs a command in a disposable Docker container (`Docker.Exec`, with the signature of `bench.Exec`): no network unless asked, read-only root filesystem, no Linux capabilities, `no-new-privileges`, memory without swap, bounded processes, optional fixed CPUs, and the current user. The container is always removed, even on cancellation, and `Prune` removes the ones a killed process left behind.
- `sandbox.CPUCount` and `sandbox.GoEnv`, the CPU count of a `--cpuset-cpus` list and the Go environment of the online and offline phases.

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

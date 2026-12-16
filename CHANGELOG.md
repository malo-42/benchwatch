# Changelog

All notable changes to this project are documented in this file.
The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `internal/bench`: parse `go test -bench` output into typed results.
- `internal/bench`: `Result.FullName` and `Samples`, to group results into one series per benchmark.
- `internal/bench`: `Compile` builds a test binary once with `go test -c`; `Run` runs it with a timeout, kills the whole process group on cancellation and parses its results.
- `internal/stats`: median, exact confidence interval of the median, exact Mann-Whitney U test with ties, and `Compare`, formatted like `benchstat`.

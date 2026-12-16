# benchwatch

[![CI](https://github.com/malo-42/benchwatch/actions/workflows/ci.yml/badge.svg)](https://github.com/malo-42/benchwatch/actions/workflows/ci.yml)

Continuous benchmarking for Go: catch performance regressions in every pull request and explain why a function got slower.

> **Status:** version 1.0. `bw` works on any Go repository with benchmarks, on your machine or in GitHub Actions. The service, a GitHub App that measures each pull request in containers, with its dashboard, starts with `docker compose up`.

[Quick start](#quick-start) · [Usage](#usage) · [GitHub Action](#github-action) · [GitHub App and dashboard](#github-app) · [Contributing](#contributing)

## Why

A performance regression almost never shows up in code review. A `string` conversion inside a loop, or a closure that makes a variable escape to the heap, is invisible when reading a diff. It is usually discovered weeks later, in production.

benchwatch runs the benchmarks of both versions, decides with a real statistical test whether they differ, and points at the probable cause.

## Quick start

You need Go 1.27.4 or newer and Git. Already at ease with Go benchmarks? Install `bw`, then jump to [Usage](#usage).

### 1. Install bw

```sh
go install github.com/malo-42/benchwatch/cmd/bw@latest
bw version
```

`go install` puts programs in `~/go/bin` (more precisely `$(go env GOPATH)/bin`). If your shell answers `bw: command not found`, that directory is not in your `PATH` yet. Add it, then open a new terminal:

```sh
echo 'export PATH="$PATH:$HOME/go/bin"' >> ~/.bashrc    # ~/.zshrc with zsh
```

No configuration, no server. You can also download `bw` for Linux or macOS from the [releases](https://github.com/malo-42/benchwatch/releases), or install Go itself from [go.dev/doc/install](https://go.dev/doc/install). With an older Go from your distribution, `GOTOOLCHAIN=auto go install …` fetches the Go that `bw` needs.

### 2. Try it on a small project

A benchmark is a function `BenchmarkXxx(b *testing.B)` in a `_test.go` file, which runs the code to measure in a `for b.Loop()` loop: `go test -bench .` runs it and prints the time of one call. Create a module with one function and its benchmark, and commit it:

```sh
mkdir hello && cd hello
git init && go mod init example.com/hello
cat > hello.go <<'GO'
package hello

// Greet returns a greeting for name.
func Greet(name string) string {
	return "Hello, " + name + "!"
}
GO
cat > hello_test.go <<'GO'
package hello

import "testing"

func BenchmarkGreet(b *testing.B) {
	for b.Loop() {
		Greet("Gopher")
	}
}
GO
git add . && git commit -m "first version"
```

Now change `Greet` the way many people would, with `fmt.Sprintf`, and do not commit:

```sh
cat > hello.go <<'GO'
package hello

import "fmt"

// Greet returns a greeting for name.
func Greet(name string) string {
	return fmt.Sprintf("Hello, %s!", name)
}
GO
bw compare
```

`bw compare` measures the last commit and your current files ten times each, alternately, which takes about half a minute here:

```console
$ bw compare
bw: base HEAD (3a7ce5d), head . (working tree)
bw: 1 package(s) compiled, 10 alternating rounds
…
VERDICT     PACKAGE  BENCHMARK  UNIT       BASE        HEAD        DELTA     P
regression  hello    Greet-4    ns/op      13.36 ± 2%  51.22 ± 3%  +283.49%  0.000
regression  hello    Greet-4    B/op       0 ± 0%      16 ± 0%     ?         0.000
regression  hello    Greet-4    allocs/op  0 ± 0%      1 ± 0%      ?         0.000

regressions 3 · improvements 0 · negligible 0 · unchanged 0 · uncertain 0 · modified 0

Probable causes · hello Greet-4 (ns/op)
  1. compiler · hello.go:7 · Greet: name escapes to heap
  2. profile · 94% in fmt.Sprintf (0% before)
  3. profile · 42% in fmt.(*pp).doPrintf (0% before)
…
```

### 3. Read the report

- **One row per benchmark and unit.** `ns/op` is the time of one call, in nanoseconds. `B/op` and `allocs/op` are the bytes and the number of memory allocations of one call.
- **`BASE` and `HEAD`** are the medians of the ten runs of each version. `± 2%` is the width of their 95% confidence interval: a small value means stable measurements. `DELTA` is the change of the median, or `?` when the base is 0.
- **`P`** is the p-value of the statistical test: the probability of seeing such a difference if the code had not changed. A change is a `regression` or an `improvement` only when `P` is below 0.05 and the change is at least 5%: noise alone almost never gets there.
- **Probable causes** come from the compiler and from profiles of the benchmark. Here, `fmt.Sprintf` makes `name` escape to the heap, hence one allocation per call, and takes 94% of the time. They are clues with their evidence, not proofs.

The exit code is `1` when there is a regression, which makes `bw compare` easy to use in a script or a CI job.

### 4. On your own project

Run `bw compare` anywhere inside a Go module that lives in a Git repository and has benchmarks: it compares your last commit with your current files. `bw compare main` compares the branch `main` with your current files. Your files are never modified: each version is measured in a temporary copy. The next section shows every way to pick the two versions.

## Usage

Run `bw compare` from anywhere inside a Go module that lives in a Git repository. The verdict comes first, then the evidence. Rows marked `~` did not change significantly:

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

`bw` also runs in the CI of any Go repository and publishes its report as a pull request comment, updated at each push. There is no server to host. The action is on the GitHub Marketplace as [Go benchmark regression check (benchwatch)](https://github.com/marketplace/actions/go-benchmark-regression-check-benchwatch). Add this workflow as `.github/workflows/benchwatch.yml`:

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
      - uses: malo-42/benchwatch@v1
```

`uses:` needs a version of the action, and GitHub has no `@latest`. Pick one of:

| Version | Gets |
| --- | --- |
| `@v1` | the latest 1.x version, moved at each release: fixes and new features without breaking changes (recommended) |
| `@v1.0.1` | this exact version, until you change it |
| `@<commit SHA>` | this exact code: a tag can move, a full SHA cannot (the strictest choice) |

Its inputs are all optional:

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

## Contributing

Bug reports and pull requests are welcome. [CONTRIBUTING.md](CONTRIBUTING.md) explains how benchwatch is built, how to set up a machine and run the tests, and the conventions of the project.

## License

MIT, see [LICENSE](LICENSE).

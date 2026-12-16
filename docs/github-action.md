# The GitHub Action

`action.yml`, at the root of the repository, makes benchwatch a [composite action](https://docs.github.com/en/actions/sharing-automations/creating-actions/creating-a-composite-action). It contains only calls to `bw`: all the work is done in Go, and tested.

On the GitHub Marketplace, the action is [Go benchmark regression check (benchwatch)](https://github.com/marketplace/actions/go-benchmark-regression-check-benchwatch): the `name` of `action.yml` must be unique there, and `benchwatch` is the login of a GitHub organization. Workflows refer to it by its repository, `malo-42/benchwatch`, whatever its name.

## Usage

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
        with:
          count: "12"
          args: -bench Parse -pkg ./internal/...
```

`uses:` needs a version of the action: a tag, a branch or a commit. GitHub has no `@latest`. Pick one of:

| Version | Gets |
| --- | --- |
| `@v1` | the latest 1.x version, moved at each release: fixes and new features without breaking changes (recommended) |
| `@v1.0.1` | this exact version, until you change it |
| `@<commit SHA>` | this exact code: a tag can move, a full SHA cannot (the strictest choice) |

The Release workflow moves `v1` to each new 1.x version ([release.md](release.md#what-the-release-workflow-does)).

`fetch-depth: 0` is required: by default `actions/checkout` fetches a single commit, and `bw` needs both the base and the head of the pull request.

## What it does

1. **Install bw** from the code of the action: `go install ./cmd/bw` in `$GITHUB_ACTION_PATH`. `setup-go` sets `GOTOOLCHAIN=local`; this step alone sets `GOTOOLCHAIN=auto`, so a repository on an older Go still gets the toolchain that `bw` needs. Benchmarks are then compiled with the Go version of the repository.
2. **Compare and comment.** The inputs and the commits of the pull request reach the script only through environment variables, never by `${{ }}` substitution inside the script, which would allow script injection from a pull request title or branch name. The script runs

   ```sh
   bw compare -count "$COUNT" -markdown $ARGS "$BASE_SHA...$HEAD_SHA" > "$RUNNER_TEMP/bw.md"
   ```

   appends the report to the job summary, then publishes it with `bw comment -file "$RUNNER_TEMP/bw.md"`. If publishing fails, for example for a pull request from a fork whose token is read-only, it writes a warning instead. It exits with the code of `bw compare`: a regression makes the job fail, even without a comment. If `bw compare` itself fails (code 2), nothing is published.

## The comment

`bw comment` reads `GITHUB_TOKEN`, `GITHUB_REPOSITORY`, `GITHUB_EVENT_PATH` (the number of the pull request is in the event) and, if set, `GITHUB_API_URL`. It calls `github.Client.UpsertComment`, which:

- reads the comments of the pull request page by page (`GET /repos/{repo}/issues/{pr}/comments?per_page=100&page=N`);
- updates the first comment whose body starts with the hidden marker `<!-- benchwatch -->` (`PATCH /repos/{repo}/issues/comments/{id}`);
- or creates it (`POST /repos/{repo}/issues/{pr}/comments`).

So each pull request has a single benchwatch comment, updated at each push. Every request sends `Accept: application/vnd.github+json`, `X-GitHub-Api-Version: 2026-03-10` and the token.

## Noise

Shared CI machines are noisy: the same benchmark can move by more than 10% between two runs. Alternating rounds and the Mann-Whitney test limit false alarms, and the Markdown report reminds readers to trust `allocs/op` first, because it depends almost only on the code.

## Troubleshooting

| Symptom | Cause |
| --- | --- |
| `Resource not accessible by integration` | `permissions: pull-requests: write` is missing, or the pull request comes from a fork. |
| `workspace: unknown revision` | `actions/checkout` ran without `fetch-depth: 0`. |
| The comment is duplicated | The body did not start with the marker; `bw comment` always adds it. |

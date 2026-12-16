# Worker and job queue

`cmd/worker` takes jobs from a queue stored in PostgreSQL and runs them. There are three kinds of jobs:

| Kind | Payload | What it does |
| --- | --- | --- |
| `measure` | `{"run_id": 12, "merge_base": true}` | measures a run against its base in Docker containers, compares the two versions, explains the regressions and stores everything |
| `publish` | `{"run_id": 12}` | publishes the state of a run on GitHub: its check run and, once it is done, the comment of its pull request |
| `approve` | `{"run_id": 12, "login": "octocat"}` | queues the waiting run of a fork if the user who added the label `benchwatch:run` can write to the repository |

The API enqueues them, for each webhook of the GitHub App ([github-app.md](github-app.md)) and for each run requested with `POST /api/repos/{id}/runs` ([api.md](api.md)). You can also enqueue one by hand (see [Try it](#try-it)).

## The queue

The queue is the `jobs` table (`migrations/0002_jobs.sql`), managed by `internal/queue`:

```mermaid
stateDiagram-v2
    [*] --> queued: Enqueue (NOTIFY jobs)
    queued --> running: Claim (FOR UPDATE SKIP LOCKED, attempts + 1)
    running --> done: Complete
    running --> queued: Retry (run_after = now + backoff)
    running --> queued: Release (shutdown, attempt not counted)
    running --> queued: RequeueStale (worker silent for StaleAfter)
    running --> failed: Fail (permanent error or last attempt)
```

| Column | Meaning |
| --- | --- |
| `kind`, `payload` | What to do (`measure`, `publish`, `approve`) and its JSON parameters (`{"run_id": 12}`). |
| `status` | `queued`, `running`, `done` or `failed`. |
| `attempts`, `max_attempts` | Attempts started so far, and the limit (3 by default, 8 for `publish`). |
| `run_after` | The job is not taken before this date: it delays retries. |
| `locked_by`, `locked_at` | The worker running the job and its last heartbeat, set exactly while the job is `running`. |
| `last_error` | The error of the last failed attempt, at most 4 KiB. |

How the pieces fit:

- **Taking a job.** `Claim` selects the oldest ready job of the worker's kinds with `FOR UPDATE SKIP LOCKED` and marks it `running` in the same statement. Two workers never get the same job, and neither waits for the other: a row locked by one is skipped by the other.
- **Waking up.** A trigger sends `NOTIFY jobs` whenever a job becomes `queued`, when the transaction commits. Each worker process keeps one connection in `LISTEN jobs` and wakes its idle workers. It also polls every 30 seconds, in case a notification was lost while the connection was down.
- **Retries.** A failed attempt goes back to the queue after a backoff of 10 s, then 20 s, 40 s… up to 10 minutes. An error wrapped with `queue.Permanent`, or the last attempt, fails the job at once.
- **Heartbeats.** A running job is touched every 15 seconds. A job untouched for 2 minutes belongs to a worker that died: a sweeper puts it back in the queue. If the worker was only slow and finds out that it lost the job, the handler is cancelled with `queue.ErrLost` and nothing is written.
- **Panics.** A handler that panics fails its attempt like an error; the worker keeps running.

`queue.Enqueue` takes a `*store.Queries`, so a job can be enqueued in the same transaction as the run it measures: both exist, and the workers wake up, only if the transaction commits.

## The pools

`queue.Pool` runs `Workers` goroutines that claim and run jobs of some kinds, plus one listener and one sweeper, in an `errgroup`. Database errors are logged and retried; they never stop the pool.

`cmd/worker` runs two pools side by side, in another `errgroup`:

- `measure` jobs, `BENCHWATCH_WORKERS` at a time;
- `publish` and `approve` jobs, two at a time. They only talk to GitHub and take a second each, so they never wait behind a measurement of several minutes.

**Graceful shutdown.** On `SIGINT` or `SIGTERM` (`signal.NotifyContext`), the pools stop taking jobs. Running jobs get `BENCHWATCH_SHUTDOWN_GRACE` (30 s by default) to finish; after that their context is cancelled, their containers are removed, and the jobs are given back to the queue without counting the attempt, so another worker runs them from the start. `cmd/worker` exits with `0` once everything is settled.

One worker at a time is the default (`BENCHWATCH_WORKERS=1`): two benchmarks running side by side on the same machine disturb each other's measurements.

## The measure job

The payload is `{"run_id": N}`, where run `N` has a `base_sha`, or `{"run_id": N, "merge_base": true}` for a pull request. The job:

1. **Fetches, with network.** In a first container: `git fetch --filter=tree:0` of the two commits, a treeless partial clone that brings the history without the files (a commit of a pull request can be fetched by its hash). With `merge_base`, the base becomes the merge base of the two commits, the base that GitHub shows for a pull request. Then one `git worktree` per commit, whose files git fetches on demand, and `go mod download`. The module and build caches live in `BENCHWATCH_CACHE_DIR` and are shared by all jobs. With a GitHub App, git authenticates with an installation token ([github-app.md](github-app.md#configure-benchwatch)), so private repositories work.
2. **Measures, without network.** In a second container (`--network none`, read-only, no capabilities, bounded CPU, memory and processes; see [sandbox.md](sandbox.md)): lists the packages of both versions, compiles one test binary per package and version, runs them alternately `count` times, and compares them with the settings of the repository (`threshold`, `alpha`, `count`, `bench`, `packages`).
3. **Applies the guards** of `bw compare`: a benchmark whose code or `testdata` changed gets the verdict `modified`.
4. **Explains the regressions** with the compiler decisions and the profiles ([explanations.md](explanations.md)). If this step fails, the verdicts are kept without their causes.
5. **Saves, in one transaction:** the base run, the samples of both runs, the comparisons and their findings, the run marked `done` with the base that was measured, and its `publish` job.

Each change of the status of the run (`running`, `done`, `failed`, back to `queued`) enqueues a `publish` job in the same transaction.

While it works, the job announces its phases on the PostgreSQL channel `run_events`, for the dashboard: `fetching`, `compiling`, `measuring` at the start of each round (round 3 of 10), and `explaining` ([dashboard.md](dashboard.md#live-progress)). An announcement that fails is logged and the job goes on: the progress is a convenience, the results are not.

After fetching, the job reads the committer date of both commits with git. The head run gets it when it starts and the base run when it is recorded (`runs.committed_at`), so that the history of a benchmark follows the order of the commits, not the order of the measurements. A date that git cannot give is logged and left out.

Failures:

| Problem | Result |
| --- | --- |
| The code does not compile, a benchmark fails, no benchmark found | Permanent: the run is `failed` with the tail of the compiler or test output in `runs.error`. |
| The job takes longer than `BENCHWATCH_JOB_TIMEOUT` | Permanent: a benchmark that never ends would not end the next time either. |
| Anything else (Docker, network, database) | Retried; the run goes back to `queued`, and fails after the last attempt. |
| The run is already `done`, `failed` or `cancelled` | Nothing to do: the job completes. A run cancelled while it was fetched stops there. |
| The run is `waiting` | Permanent: a run from a fork is only measured once it is approved. |
| The two commits have no common ancestor, or the merge base is the head | Permanent: there is nothing to compare. |

## The publish and approve jobs

A `publish` job reads the run as it is when the job runs, not as it was when the job was enqueued, and turns it into a check run named `benchwatch` and, for a pull request run that is `done`, into the single comment of the pull request. It sends only what changed since the last publication (`github_checks` keeps its SHA-256), under an advisory lock per pull request, so two workers never create two check runs or two comments. A comment is not replaced by the report of an older run. Without a GitHub App, the job completes without doing anything. See [github-app.md](github-app.md#what-gets-published) for what is published, and [ADR 0004](adr/0004-github-par-les-jobs.md) for why it goes through jobs.

An `approve` job asks GitHub for the permission of the user on the repository. With `write` or `admin`, the waiting run becomes `queued` with its `measure` job and its `publish` job, in one transaction; otherwise nothing changes.

## Interfaces

The measure handler depends on three interfaces defined in `cmd/worker`, the consumer: `Sandbox` (`*sandbox.Docker`), `Runner` (`bench.Runner`) and `Analyzer` (`explain.Runner`). The tests replace the containers with a local executor.

## Configuration

Everything comes from environment variables, validated at startup: an invalid value stops the worker with exit code `2` and the list of all the problems.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DATABASE_URL` | required | PostgreSQL URL, like `postgres://user:password@host:5432/name` |
| `BENCHWATCH_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |
| `BENCHWATCH_LOG_FORMAT` | `text` | `text` or `json` |
| `BENCHWATCH_WORKER_ID` | `<hostname>-<pid>` | name of the worker in `jobs.locked_by`, unique among running workers |
| `BENCHWATCH_WORKERS` | `1` | jobs run at the same time, 1 to 64 |
| `BENCHWATCH_WORK_DIR` | `<temp dir>/benchwatch-work` | absolute directory of the job checkouts, removed after each job |
| `BENCHWATCH_CACHE_DIR` | `<user cache dir>/benchwatch` | absolute directory of the Go module and build caches |
| `BENCHWATCH_GIT_URL` | `https://github.com/{owner}/{name}.git` | where repositories are fetched from |
| `BENCHWATCH_SANDBOX_IMAGE` | `golang:1.27.5` | image of the containers |
| `BENCHWATCH_SANDBOX_CPUSET` | all CPUs | CPUs of the containers, like `2-3`; `GOMAXPROCS` follows |
| `BENCHWATCH_SANDBOX_MEMORY_MB` | `2048` | memory of a container in MiB, swap included |
| `BENCHWATCH_SANDBOX_PIDS` | `512` | processes of a container |
| `BENCHWATCH_JOB_TIMEOUT` | `30m` | maximum duration of a job |
| `BENCHWATCH_SHUTDOWN_GRACE` | `30s` | time given to running jobs on `SIGTERM` |
| `BENCHWATCH_GITHUB_CLIENT_ID` | none | the GitHub App; without it, nothing is published and repositories are fetched without a token |
| `BENCHWATCH_GITHUB_PRIVATE_KEY_FILE` or `BENCHWATCH_GITHUB_PRIVATE_KEY` | none | the private key of the App, required with the client ID ([github-app.md](github-app.md#configure-benchwatch)) |
| `BENCHWATCH_GITHUB_API_URL`, `BENCHWATCH_GITHUB_URL` | `https://api.github.com`, `https://github.com` | the GitHub to talk to; the token is only sent when `BENCHWATCH_GIT_URL` points at `BENCHWATCH_GITHUB_URL` |
| `BENCHWATCH_PUBLIC_URL` | none | the address of the dashboard, like `https://bench.example.com`; with it, each check run gets a **Details** link to its run, and the comment a link at the bottom |
| `BENCHWATCH_SANDBOX_USER` | the user of the worker | `uid:gid` that runs the commands of the containers, like `65532:65532`, never `0`. Required when the worker runs as root; another user than the worker's needs root, which gives it the directories |
| `BENCHWATCH_ADMIN_ADDR` | `localhost:6061` | the admin address: metrics, profiles and health checks ([operations.md](operations.md)); `off` turns it off |

At startup the worker serves its admin address, applies the migrations, creates its directories and gives the cache to `BENCHWATCH_SANDBOX_USER`, removes the containers that a killed worker left behind, and pulls the image if it is missing. It removes every container of the sandbox on the Docker host, so run a single worker process per Docker host: `BENCHWATCH_WORKERS` sets how many jobs it runs at once. Then it runs a container that reads a file it wrote in the work directory and writes one in the cache: a worker that runs in a container stops there if Docker does not see its directories at the same paths ([deploy.md](deploy.md#the-worker-and-the-docker-of-the-host)). Only then does it start the pools, and report itself ready.

The measured code never runs as root: the containers run as `BENCHWATCH_SANDBOX_USER`, by default the user of the worker, and this user owns the directory of each job. When the worker runs as root, as in its image, the variable is required: the image sets `65532:65532`, a user that owns nothing on the host.

| Command | What it does |
| --- | --- |
| `worker` | runs the jobs until `SIGTERM` or Ctrl+C |
| `worker -version` | prints the version, the commit and the Go version |
| `worker -healthcheck` | asks the `/readyz` of the admin address of the worker that runs with the same environment, and exits with `0` if it is ready |

## Try it

Start PostgreSQL and the worker:

```sh
make db
DATABASE_URL='postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable' go run ./cmd/worker
```

After `make up` ([deploy.md](deploy.md)), the worker of Docker Compose runs already: skip this step, and follow it with `docker compose logs -f worker`.

In another terminal, register a repository and a run, then enqueue a job. Replace the hashes with two full commit hashes of the repository, the base first:

```sh
docker compose exec -T db psql -U benchwatch <<'SQL'
INSERT INTO repositories (github_id, owner, name, installation_id, settings)
VALUES (1, 'google', 'uuid', 1, '{"bench": "UUID_String|Parse$", "count": 8}');
INSERT INTO runs (repository_id, commit_sha, base_sha, pr_number)
VALUES (1, '<head sha>', '<base sha>', 1);
INSERT INTO jobs (kind, payload) VALUES ('measure', '{"run_id": 1}');
SQL
```

The worker logs `job started`, `fetching`, `measuring` and `job done`. Then read the verdicts and their probable causes:

```sh
docker compose exec -T db psql -U benchwatch \
  -c 'SELECT benchmark, unit, round(delta_pct::numeric, 1) AS delta, verdict FROM comparisons' \
  -c 'SELECT kind, file, line, detail FROM findings'
```

Press Ctrl+C while a job runs: the worker waits up to 30 seconds, gives the job back (`job given back`), and the next worker to start runs it again.

## Tests

| Package | Needs | What is tested |
| --- | --- | --- |
| `internal/queue` | PostgreSQL | claim with `SKIP LOCKED` under concurrency, `NOTIFY` wake-up, retries, permanent failures, panics, lost jobs, stale jobs, graceful shutdown |
| `internal/config` | nothing | defaults, every variable, every invalid value reported at once |
| `internal/github` | nothing | the App JWT and installation tokens, webhook signatures and payloads, check runs, OAuth with PKCE, against fake GitHub servers |
| `cmd/worker` | PostgreSQL, Go, Git | the measure job with a local executor: a regression found and explained, a head that does not compile, the merge base, the token sent to git, cancelled runs, retries, invalid jobs |
| `cmd/worker` | PostgreSQL | the publish and approve jobs against a fake GitHub: the life of a check run, the comment of a pull request, an older run, a failed comment, concurrent publications |
| `cmd/worker` | PostgreSQL, Docker | the real binary entry point with real containers, from the queued job to the stored verdicts, the check of the mounts, `-healthcheck` and the metrics of the job |

`make test-all` starts PostgreSQL and runs all of them; without `BENCHWATCH_TEST_DATABASE_URL` or Docker, those tests are skipped.

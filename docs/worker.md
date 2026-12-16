# Worker and job queue

`cmd/worker` takes jobs from a queue stored in PostgreSQL and runs them: today, one kind of job, `measure`, which measures a run against its base in Docker containers, compares the two versions, explains the regressions and stores everything. The API enqueues them (`POST /api/repos/{id}/runs`, see [api.md](api.md)), and so will the GitHub App for each pull request; you can also enqueue one by hand (see [Try it](#try-it)).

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
| `kind`, `payload` | What to do (`measure`) and its JSON parameters (`{"run_id": 12}`). |
| `status` | `queued`, `running`, `done` or `failed`. |
| `attempts`, `max_attempts` | Attempts started so far, and the limit (3 by default). |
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

## The pool

`queue.Pool` runs `Workers` goroutines that claim and run jobs, plus one listener and one sweeper, in an `errgroup`. Database errors are logged and retried; they never stop the pool.

**Graceful shutdown.** On `SIGINT` or `SIGTERM` (`signal.NotifyContext`), the pool stops taking jobs. Running jobs get `BENCHWATCH_SHUTDOWN_GRACE` (30 s by default) to finish; after that their context is cancelled, their containers are removed, and the jobs are given back to the queue without counting the attempt, so another worker runs them from the start. `cmd/worker` exits with `0` once everything is settled.

One worker at a time is the default (`BENCHWATCH_WORKERS=1`): two benchmarks running side by side on the same machine disturb each other's measurements.

## The measure job

The payload is `{"run_id": N}`, where run `N` has a `base_sha`. The job:

1. **Fetches, with network.** In a first container: `git fetch --depth=1` of the two commits (a commit of a pull request can be fetched by its hash), one `git worktree` per commit, then `go mod download`. The module and build caches live in `BENCHWATCH_CACHE_DIR` and are shared by all jobs.
2. **Measures, without network.** In a second container (`--network none`, read-only, no capabilities, bounded CPU, memory and processes; see [sandbox.md](sandbox.md)): lists the packages of both versions, compiles one test binary per package and version, runs them alternately `count` times, and compares them with the settings of the repository (`threshold`, `alpha`, `count`, `bench`, `packages`).
3. **Applies the guards** of `bw compare`: a benchmark whose code or `testdata` changed gets the verdict `modified`.
4. **Explains the regressions** with the compiler decisions and the profiles ([explanations.md](explanations.md)). If this step fails, the verdicts are kept without their causes.
5. **Saves, in one transaction:** the base run, the samples of both runs, the comparisons and their findings, and the run marked `done`.

Failures:

| Problem | Result |
| --- | --- |
| The code does not compile, a benchmark fails, no benchmark found | Permanent: the run is `failed` with the tail of the compiler or test output in `runs.error`. |
| The job takes longer than `BENCHWATCH_JOB_TIMEOUT` | Permanent: a benchmark that never ends would not end the next time either. |
| Anything else (Docker, network, database) | Retried; the run goes back to `queued`, and fails after the last attempt. |
| The run is already `done` or `failed` | Nothing to do: the job completes. |

The handler depends on three interfaces defined in `cmd/worker`, the consumer: `Sandbox` (`*sandbox.Docker`), `Runner` (`bench.Runner`) and `Analyzer` (`explain.Runner`). The tests replace the containers with a local executor.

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
| `BENCHWATCH_SANDBOX_IMAGE` | `golang:1.27.4` | image of the containers |
| `BENCHWATCH_SANDBOX_CPUSET` | all CPUs | CPUs of the containers, like `2-3`; `GOMAXPROCS` follows |
| `BENCHWATCH_SANDBOX_MEMORY_MB` | `2048` | memory of a container in MiB, swap included |
| `BENCHWATCH_SANDBOX_PIDS` | `512` | processes of a container |
| `BENCHWATCH_JOB_TIMEOUT` | `30m` | maximum duration of a job |
| `BENCHWATCH_SHUTDOWN_GRACE` | `30s` | time given to running jobs on `SIGTERM` |

At startup the worker applies the migrations, removes the containers that a killed worker left behind, pulls the image if it is missing, then starts the pool.

## Try it

Start PostgreSQL and the worker:

```sh
make db
DATABASE_URL='postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable' go run ./cmd/worker
```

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
| `cmd/worker` | PostgreSQL, Go, Git | the measure job with a local executor: a regression found and explained, a head that does not compile, retries, invalid jobs |
| `cmd/worker` | PostgreSQL, Docker | the real binary entry point with real containers, from the queued job to the stored verdicts |

`make test-all` starts PostgreSQL and runs all of them; without `BENCHWATCH_TEST_DATABASE_URL` or Docker, those tests are skipped.

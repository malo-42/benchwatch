# Operating benchwatch

What the API and the worker tell the people who run them: health checks, metrics, alerts, profiles and logs. To install the service, see [deploy.md](deploy.md).

## The admin address

Each binary serves a second HTTP server, on `BENCHWATCH_ADMIN_ADDR`, that users never reach:

| Path | What it serves |
| --- | --- |
| `GET /metrics` | the metrics, in the Prometheus text format |
| `GET /debug/pprof/` | the profiles of `net/http/pprof`: CPU, heap, allocations, goroutines, blocking, mutexes, execution trace |
| `GET /healthz` | liveness: `200 {"status":"ok"}` while the process answers |
| `GET /readyz` | readiness: `200 {"status":"ok"}`, or `503 {"status":"unavailable","error":"..."}` |

| Binary | Default | In the images | Published by Compose |
| --- | --- | --- | --- |
| `cmd/api` | `localhost:6060` | `:6060` | `127.0.0.1:6060` |
| `cmd/worker` | `localhost:6061` | `:6061` | `127.0.0.1:6061` |

`BENCHWATCH_ADMIN_ADDR=off` turns it off. Keep it private: a profile costs CPU while it runs, and shows the internals of the process. That is why it is a server of its own rather than routes of the API, which goes through the rate limit and the sessions, and is public. Prometheus reaches it on the network of Compose.

## Health checks

| Binary | Ready when |
| --- | --- |
| `cmd/api` | PostgreSQL answers within 2 seconds. The API also answers `/healthz` and `/readyz` on its public address, for a load balancer. |
| `cmd/worker` | the worker has started (migrations applied, directories created, Docker and the image checked, the mounts checked by a container), and PostgreSQL and Docker answer within 2 seconds. |

`-healthcheck` checks the process that runs with the same environment, and exits with `0` if it is ready, `1` otherwise, with the reason on stderr. The images have no shell and no `curl`: their `HEALTHCHECK` is this flag. `api -healthcheck` asks the `/readyz` of `BENCHWATCH_ADDR`, `worker -healthcheck` the one of `BENCHWATCH_ADMIN_ADDR` (exit code `2` if it is off).

```console
$ docker compose exec worker /usr/local/bin/worker -healthcheck; echo $?
0
$ curl -s localhost:6061/readyz
{"status":"ok"}
```

## Metrics

Besides the metrics of the Go runtime (`go_*`: goroutines, memory, garbage collector) and of the process (`process_*`: CPU, resident memory, open files), each binary exports `go_build_info`, whose `version` label is the version of benchwatch, and these:

| Metric | Type | Labels | Meaning |
| --- | --- | --- | --- |
| `benchwatch_http_requests_total` | counter | `route`, `code` | requests answered by the API. `route` is the pattern of the route, like `GET /api/runs/{id}`, `web` for the files of the dashboard, `none` for a `404` or a `405` |
| `benchwatch_http_request_duration_seconds` | histogram | `route` | time taken to answer, without the event streams, which last minutes by design |
| `benchwatch_event_streams` | gauge | | event streams open on this API process |
| `benchwatch_jobs_total` | counter | `kind`, `outcome` | jobs run by this worker: `done`, `retried` (the attempt failed, the job will be tried again), `failed` (for good), `released` (given back at shutdown), `lost` (taken back from a worker that looked dead) |
| `benchwatch_job_duration_seconds` | histogram | `kind` | time taken by a job, whatever its outcome, from 0.1 s to an hour |
| `benchwatch_jobs_running` | gauge | `kind` | jobs running in this worker |
| `benchwatch_queue_jobs` | gauge | `kind`, `state` | jobs of the queue that are not finished: `ready`, `delayed` (waiting to be retried) or `running`, read from PostgreSQL at each scrape |
| `benchwatch_queue_oldest_ready_seconds` | gauge | `kind` | how long the oldest ready job of each kind has waited for a worker, `0` without ready jobs |

The kinds are `measure`, `publish` and `approve` ([worker.md](worker.md)), always reported, at `0` when there is no job, so that an alert sees `0` rather than nothing. The queue is shared: every worker reports the same queue, so take the `max`, not the `sum`, of the `benchwatch_queue_*` metrics.

A few queries for the **Graph** page of Prometheus:

```promql
# Requests per second, by route
sum by (route) (rate(benchwatch_http_requests_total[5m]))

# 95th percentile of the response time, by route
histogram_quantile(0.95, sum by (route, le) (rate(benchwatch_http_request_duration_seconds_bucket[5m])))

# Share of server errors
sum(rate(benchwatch_http_requests_total{code=~"5.."}[5m])) / sum(rate(benchwatch_http_requests_total[5m]))

# Median duration of a measurement
histogram_quantile(0.5, sum by (le) (rate(benchwatch_job_duration_seconds_bucket{kind="measure"}[1h])))

# Measurements waiting, and for how long
max(benchwatch_queue_jobs{kind="measure", state="ready"})
max(benchwatch_queue_oldest_ready_seconds{kind="measure"})
```

## Alerts

[deploy/alerts.yml](../deploy/alerts.yml) holds five rules, which the profile `monitoring` loads into Prometheus ([deploy.md](deploy.md#monitoring)):

| Alert | Fires when | What to do |
| --- | --- | --- |
| `BenchwatchDown` (critical) | Prometheus cannot scrape the API or the worker for 5 minutes | `docker compose ps`, then the logs of the service |
| `BenchwatchMeasurementsWaiting` | a measurement waits for a worker for over an hour, for 5 minutes | a job that never ends (`BENCHWATCH_JOB_TIMEOUT`), or too few workers for the pull requests |
| `BenchwatchGitHubBacklog` | a `publish` or `approve` job waits for over 10 minutes, for 5 minutes | GitHub is down or refuses the App: the worker logs why |
| `BenchwatchJobsFailing` | more than 3 jobs of a kind failed in the last hour | the logs of the worker; a pull request that does not compile fails its job too |
| `BenchwatchAPIErrors` | more than 5% of the requests answer `5xx`, for 10 minutes | the logs of the API at level `ERROR`, and `/readyz` |

`promtool check rules deploy/alerts.yml` checks the file after a change.

## Profiles

The admin address serves the profiles of [net/http/pprof](https://pkg.go.dev/net/http/pprof), which `go tool pprof` reads directly:

```sh
go tool pprof 'http://localhost:6060/debug/pprof/profile?seconds=30'   # CPU of the API for 30 s
go tool pprof http://localhost:6061/debug/pprof/heap                   # memory in use by the worker
go tool pprof http://localhost:6061/debug/pprof/allocs                 # every allocation since the start
curl -s 'http://localhost:6061/debug/pprof/goroutine?debug=2'          # the stack of every goroutine
curl -so trace.out 'http://localhost:6060/debug/pprof/trace?seconds=5' && go tool trace trace.out
```

`go tool pprof` opens an interactive prompt (`top`, `list Func`, `web`); `-http=:8081` opens its web interface instead. These profiles are the ones of the API and the worker themselves; the measured code is profiled by the worker in its containers ([profiles.md](profiles.md)).

## Logs

Both binaries log with `log/slog`, as `key=value` text by default and as JSON lines in the images (`BENCHWATCH_LOG_FORMAT`). One line per request for the API ([api.md](api.md#logs)), and one line per step of each job for the worker. Durations are nanoseconds in JSON.

```sh
docker compose logs -f worker
# Errors and warnings only
docker compose logs --no-log-prefix api worker | jq -c 'select(.level == "ERROR" or .level == "WARN")'
# The slowest requests
docker compose logs --no-log-prefix api | jq -c 'select(.msg == "request" and .duration > 1e9) | {route, status, duration}'
```

| Message | Binary | Meaning |
| --- | --- | --- |
| `starting` | both | the version, the commit and the Go version of the binary |
| `admin server listening` | both | the admin address, once it listens |
| `checking image`, `orphan containers removed` | worker | the start of the worker, before it is ready |
| `pool started`, `pool stopped` | worker | the pools of jobs |
| `job started`, `job done`, `job will be retried`, `job failed`, `job given back` | worker | the life of each job |
| `not ready` | both | a failed readiness check, with its reason |
| `shutting down`, `server stopped` | api | a graceful stop |
| `server` at level `ERROR` | api | an error stopped the API, logged with it |
| `worker stopped` at level `ERROR` | worker | an error stopped the worker, logged with it |

## Versions

```console
$ docker compose exec api /usr/local/bin/api -version
api v1.0.0 (commit 3f1c2a9d4e5b, go1.27.5)
```

Go stamps the version into the binaries from the Git tag of the commit they are built from, or a pseudo-version like `v1.0.1-0.20261216141732-4d57d8921890` between two tags, followed by `+dirty` for uncommitted changes. The images get it too: `.git` is part of their build context. The `starting` log line and the metric `go_build_info` give the same version.

# REST API

`cmd/api` serves the REST API of benchwatch: the repositories a user can see, the history of their benchmarks, the runs with their verdicts and probable causes, live events of the runs, and the settings of a repository. It also receives the webhooks of the GitHub App, signs users in with GitHub ([github-app.md](github-app.md)), and serves the dashboard on every other path ([dashboard.md](dashboard.md)). It is built on `net/http` alone: the router of the standard library (`http.ServeMux` with methods and wildcards) and middlewares of its own, in `internal/httpapi`.

The full description is [internal/httpapi/openapi.json](../internal/httpapi/openapi.json) (OpenAPI 3.1), also served at `GET /api/openapi.json`. A test checks that it documents every route and only them, and the response bodies of the tests are checked against its schemas.

## Running it

```sh
make db
DATABASE_URL='postgres://benchwatch:benchwatch@localhost:5432/benchwatch?sslmode=disable' go run ./cmd/api
```

It applies the migrations, listens on `:8080` and stops gracefully on `SIGTERM` or Ctrl+C: it stops accepting connections, ends the event streams and gives the running requests `BENCHWATCH_SHUTDOWN_GRACE` to finish. Open <http://localhost:8080> for the dashboard. Its metrics, profiles and health checks are on another address, `localhost:6060` ([operations.md](operations.md)).

With `-version`, it prints its version instead. With `-healthcheck`, it exits with `0` if the API that runs with the same environment is ready, `1` otherwise: the image checks its health this way.

| Variable | Default | Meaning |
| --- | --- | --- |
| `DATABASE_URL` | required | PostgreSQL URL |
| `BENCHWATCH_ADDR` | `:8080` | address to listen on |
| `BENCHWATCH_PUBLIC_URL` | `http://localhost:8080` | the origin users open, without a path; the session cookie is `Secure` when it is `https` |
| `BENCHWATCH_SESSION_TTL` | `720h` | lifetime of a session, 1h to 8760h |
| `BENCHWATCH_RATE_LIMIT` | `20` | requests per second allowed to one client on `/api` |
| `BENCHWATCH_RATE_BURST` | `40` | requests one client may send at once |
| `BENCHWATCH_TRUST_PROXY` | `false` | behind a reverse proxy: the client address is the last one of `X-Forwarded-For` |
| `BENCHWATCH_SHUTDOWN_GRACE` | `30s` | time given to running requests on `SIGTERM` |
| `BENCHWATCH_LOG_LEVEL`, `BENCHWATCH_LOG_FORMAT` | `info`, `text` | like the worker |
| `BENCHWATCH_ADMIN_ADDR` | `localhost:6060` | the admin address: metrics, profiles and health checks ([operations.md](operations.md)), never the address of the API; `off` turns it off |
| `BENCHWATCH_GITHUB_CLIENT_ID`, `BENCHWATCH_GITHUB_CLIENT_SECRET`, `BENCHWATCH_GITHUB_WEBHOOK_SECRET` | none | the GitHub App, all three or none ([github-app.md](github-app.md#configure-benchwatch)); without them, webhooks and sign-in answer `503` |
| `BENCHWATCH_GITHUB_API_URL`, `BENCHWATCH_GITHUB_URL` | `https://api.github.com`, `https://github.com` | the GitHub to talk to |

## Endpoints

| Method and path | Permission | What it does |
| --- | --- | --- |
| `GET /healthz` | none | liveness: the process answers |
| `GET /readyz` | none | readiness: the database answers within 2 seconds, `503` otherwise |
| `GET /api/openapi.json` | none | the description of the API |
| `POST /webhooks/github` | signature | a delivery of the GitHub App: `202` when runs or jobs were queued, `200` otherwise, with `{"result": "...", "run_id": 12}` |
| `GET /auth/login` | none | signs in with GitHub: `302` to GitHub, which comes back to `/auth/callback` |
| `GET /auth/callback` | none | ends the sign-in: sets the session cookie, `303` to the `next` page of `/auth/login` |
| `GET /api/me` | session | the signed-in user |
| `POST /api/logout` | session | ends the session and deletes its cookie, `204` |
| `GET /api/repos` | session | the repositories the user can see, by owner and name, paginated |
| `GET /api/repos/{id}` | read | one repository, its settings with the defaults filled in, and the permission of the user |
| `PATCH /api/repos/{id}/settings` | admin | changes the settings with a JSON merge patch |
| `GET /api/repos/{id}/benchmarks` | read | every benchmark with the medians of its latest measurement, the one of the most recent commit |
| `GET /api/repos/{id}/benchmarks/{name}/history` | read | the medians of one benchmark, one point per commit, newest commit first, paginated |
| `GET /api/repos/{id}/runs` | read | the runs, the most recent first, paginated |
| `POST /api/repos/{id}/runs` | write | measures a commit against a base: creates the run, its job and its check run on GitHub, `202` with `Location` |
| `GET /api/runs/{id}` | read | a run with its comparisons (regressions first) and the count of each verdict |
| `GET /api/runs/{id}/events` | read | the life of a run as server-sent events: the run at each change of status, and the progress of the worker; ends when the run is over ([dashboard.md](dashboard.md#live-progress)) |
| `GET /api/comparisons/{id}` | read | a comparison with its probable causes, the most likely first |

The history of a repository is made of its finished runs that are not the head of a pull request: base commits measured with a pull request, pushes to the default branch, and runs requested without `pr_number`. A commit measured several times, as the head of a push and then as the base of the next one, appears once, with its latest measurement. The points follow the dates of the commits (`committed_at`, which the worker reads with git), or the date of the measurement for a run whose commit date is unknown. Medians are computed by `internal/stats` from the raw samples, like everywhere else in benchwatch. A unit that was not measured is `null`.

A run is `waiting` (a pull request from a fork, until a maintainer approves it), `queued`, `running`, then `done` or `failed`; a run that a newer commit or the closing of its pull request made useless before it started is `cancelled`, with the reason in `error`.

A benchmark name may contain a `/` (`Encode/json-8`): send it as `%2F` in the path. When two packages have a benchmark with the same name, add `?package=`; otherwise the API answers `400` and lists the packages.

## Sessions and permissions

Every route under `/api` needs a session, except `/api/openapi.json`. A session is a random token in the `bw_session` cookie: `HttpOnly` (scripts cannot read it), `SameSite=Lax` (other sites cannot send it with their forms), `Secure` when the public URL is `https`. The database only keeps the SHA-256 of the token, so reading the `sessions` table gives no access. Expired sessions are refused, and deleted every hour.

Users sign in with GitHub at `/auth/login?next=<path>`, which creates the session and copies their role on each repository of the App into `repository_access`, replacing the previous permissions (details in [github-app.md](github-app.md#sign-in-with-github)):

| Permission | Allows |
| --- | --- |
| `read` | seeing the repository, its benchmarks, runs and comparisons |
| `write` | also requesting runs |
| `admin` | also changing the settings |

A repository the user cannot see answers `404`, exactly like one that does not exist, so that its existence does not leak. A permission that is too weak answers `403`.

To try the API without a GitHub App, create a user, a session with the token `dev-token` and an access by hand:

```sh
docker compose exec -T db psql -U benchwatch <<'SQL'
INSERT INTO users (github_id, login) VALUES (1, 'me');
INSERT INTO sessions (token_hash, user_id, expires_at)
VALUES (sha256('dev-token'::bytea), 1, now() + interval '1 day');
INSERT INTO repository_access (user_id, repository_id, permission) VALUES (1, 1, 'admin');
SQL
curl -b bw_session=dev-token localhost:8080/api/repos
```

## Errors

Every error, whatever its cause, has the same shape and the `Content-Type: application/json`:

```json
{"error": {"code": "invalid_request", "message": "the request has invalid values", "request_id": "YJSZOAVWXDS6FYOAX6I2YMXYHZ",
  "details": [{"field": "count", "message": "count 2 is not between 4 and 100"}]}}
```

| Status | Code | When |
| --- | --- | --- |
| 400 | `bad_request` | malformed JSON, query parameter or cursor, ambiguous benchmark |
| 401 | `unauthorized` | no session, or an expired one; a webhook without a valid signature; a sign-in refused by the user or by GitHub |
| 403 | `forbidden` | permission too weak, or a cross-origin request |
| 404 | `not_found` | no such resource or route, or one the user cannot see |
| 405 | `method_not_allowed` | a known path with another method; the `Allow` header lists the right ones |
| 413 | `payload_too_large` | a body over 64 KiB, or a webhook over 25 MiB |
| 415 | `unsupported_media_type` | a body that is not sent as JSON |
| 422 | `invalid_request` | well-formed JSON with invalid values, one entry per field in `details` |
| 429 | `rate_limited` | too many requests; wait `Retry-After` seconds |
| 500 | `internal` | a bug; the message never contains internal details, the logs do |
| 502 | `bad_gateway` | GitHub did not answer as expected during a sign-in; the logs have the error |
| 503 | `unavailable` | the database cannot be reached, the request took longer than 10 seconds, or no GitHub App is configured |

Clients rely on `code`; `message` is for humans and may change. `request_id` is also in the `X-Request-ID` header and in the log line of the request: quote it when you report a problem.

## Pagination

Lists answer `{"items": [...], "next_cursor": "..."}`. To get the next page, send the same request with `cursor=<next_cursor>`; `next_cursor` is `null` on the last page. `limit` sets the page size (30 by default and at most 100; 100 and 500 for a history). A cursor is opaque: it encodes the sort key of the last item, so pages stay consistent while new runs arrive, which an offset would not.

## Protections

| Protection | How |
| --- | --- |
| Rate limit | a token bucket per client address on `/api` and `/auth`: `BENCHWATCH_RATE_BURST` requests at once, then `BENCHWATCH_RATE_LIMIT` per second. Health checks and webhooks are not limited. |
| Forged webhooks | the HMAC-SHA256 of the body with the webhook secret must match `X-Hub-Signature-256`, compared in constant time, before the body is even decoded. |
| Forged sign-ins | the `state` must match the one of the `bw_oauth` cookie of the browser, and the code is bound to its PKCE verifier. |
| Cross-site request forgery | `POST` and `PATCH` from another origin are refused (`http.CrossOriginProtection`, based on `Sec-Fetch-Site` and `Origin`), on top of `SameSite=Lax`. |
| Slow clients | server timeouts: 5 s to send the headers, 30 s to send the request, 60 s to write the response, 2 min idle, 64 KiB of headers. |
| Slow requests | each API request gets a 10 s context, passed down to every database query. An event stream has no such limit, and no write timeout, but ends after 30 minutes; the browser opens it again. |
| Too many streams | an API process serves at most 1,000 event streams at once, then answers `503`. Each one costs a goroutine and a few kilobytes; they all share one PostgreSQL connection. |
| Injected pages | the dashboard is sent with a strict `Content-Security-Policy`, `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin` ([dashboard.md](dashboard.md#security)). |
| Large bodies | 64 KiB at most, 25 MiB for webhooks like GitHub; unknown JSON fields are refused. |
| Panics | a panic in a handler gives a `500` and a log line with the stack; the server keeps running. |

## Logs

Every request is logged once it is answered, with `log/slog`:

```text
level=INFO msg=request method=GET path=/api/repos/1/runs route="GET /api/repos/{id}/runs" status=200 bytes=1203 duration=2.1ms request_id=… user=1
```

`route` is the pattern of the route, which groups requests better than the path. Server errors are logged at `ERROR` with their cause, health checks at `DEBUG`. The same `route` labels the metrics of the requests ([operations.md](operations.md#metrics)), and the images log JSON lines instead of text.

## Examples

```sh
B=localhost:8080; C="curl -s -b bw_session=dev-token"
$C $B/api/repos/1/benchmarks
$C "$B/api/repos/1/benchmarks/UUID_String-4/history?limit=20"
$C -X PATCH -H 'Content-Type: application/merge-patch+json' -d '{"count": 12, "bench": null}' $B/api/repos/1/settings
$C -X POST -H 'Content-Type: application/json' \
   -d '{"commit_sha": "<full hash>", "base_sha": "<full hash>"}' $B/api/repos/1/runs
$C $B/api/runs/5
$C -N $B/api/runs/5/events    # -N: print each event as it comes
```

In a merge patch, a field set to `null` goes back to the default of benchwatch, and a missing field stays as it is. The settings are validated as a whole: an invalid value changes nothing.

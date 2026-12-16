# Dashboard

`cmd/api` serves a dashboard next to the REST API: the repositories you can see on GitHub, the history of each benchmark, and each run with its verdicts, live while the worker measures it, and the probable causes of each regression.

![A run of a pull request: six regressions, and the probable causes of the first one](images/dashboard-run.png)

## Pages

| Address | What it shows |
| --- | --- |
| `/` | the repositories you can see, with a link to each one |
| `/repos/{id}` | the benchmarks of the repository with their latest medians, its runs, the most recent first, and its settings |
| `/repos/{id}/benchmarks/{name}?package=` | the history of one benchmark on the default branch: a chart per unit (time, memory, allocations), one point per commit, and the table of the measurements |
| `/runs/{id}` | a run: its commits, its status, its progress while it runs, the count of each verdict, and the comparisons, regressions first. **Why?** opens the probable causes of a comparison, with their evidence; `#c{id}` in the address opens them directly. |

Every page has its own address, which can be shared: the dashboard routes them itself with the History API, and the API answers `index.html` on every path outside `/api`, `/auth` and `/webhooks`. Without a session, a page asks you to sign in with GitHub, then comes back to it.

![The history of a benchmark, one point per commit](images/dashboard-history.png)

The history follows the commits, not the measurements: each commit of the default branch is measured as the head of its push, then again as the base of the next one, and only its latest measurement is shown, at the date of the commit.

## Live progress

Until a run is over, its page follows `GET /api/runs/{id}/events`, a stream of [server-sent events](https://html.spec.whatwg.org/multipage/server-sent-events.html) read with `EventSource`:

```text
retry: 5000

event: run
data: {"id":3,"status":"running",…}

event: progress
data: {"phase":"measuring","round":3,"rounds":10}

: ping

event: run
data: {"id":3,"status":"done",…}
```

| Event | When | Data |
| --- | --- | --- |
| `run` | when the stream opens, then at each change of status | the run, like `GET /api/runs/{id}` without its comparisons |
| `progress` | when the stream opens, if the worker is busy with the run, then at each phase | `phase`: `fetching`, `compiling`, `measuring` (with `round` and `rounds`) or `explaining` |
| `: ping` | every 20 seconds | a comment, so that proxies keep an idle stream open |

The stream ends once the run is `done`, `failed` or `cancelled`; the page then loads the verdicts. After a cut, the browser opens the stream again 5 seconds later, and gets the current state first. A stream also ends after 30 minutes, and when the API stops: the browser reconnects, and its session is checked again.

Behind the stream, PostgreSQL announces every new run and every change of status on the channel `run_events` (a trigger, [database.md](database.md#migrations)), and the worker announces its phases on the same channel. Each API process holds one connection in `LISTEN`, whatever the number of streams, and hands each event to the streams of its run without ever waiting for them: a stream that falls behind reads its run again instead. An API process serves at most 1,000 streams at once and answers `503` beyond.

## How it is built

The dashboard lives in `web/`: TypeScript in `strict` mode, built by [Vite](https://vite.dev), without a framework.

| File | Role |
| --- | --- |
| `src/schema.d.ts` | the types of the API, generated from [openapi.json](../internal/httpapi/openapi.json) by [openapi-typescript](https://openapi-ts.dev) |
| `src/api.ts` | the typed client ([openapi-fetch](https://openapi-ts.dev/openapi-fetch/)): a path, a parameter or a field that the API does not have fails the build, not the page |
| `src/main.ts` | the router, the breadcrumb and the account |
| `src/pages/*.ts` | one module per page |
| `src/live.ts` | the event stream of a run |
| `src/chart.ts` | the charts, in SVG, with their scales and ticks |
| `src/format.ts` | units (`1.52 µs`, `4 KiB`, `3 allocs`), changes, p-values and dates |
| `src/dom.ts` | `h()`, which builds the elements |
| `src/style.css` | the look, light and dark, with the colors of the system |

The build, `web/dist`, is committed with the sources. `web/embed.go` embeds it in the binaries with `go:embed`, so `go build` and `go install` need Go only, and the API serves it from memory.

### Security

The names of the packages and benchmarks and the probable causes come from the measured repositories, so from strangers. The dashboard never turns them into HTML: `h()` only creates text nodes, never `innerHTML`. On top of that, the API sends every file of the dashboard with a strict `Content-Security-Policy`:

```text
default-src 'self'; script-src 'self'; style-src 'self';
img-src 'self' https://avatars.githubusercontent.com; connect-src 'self';
frame-ancestors 'none'; base-uri 'none'; form-action 'self'
```

No script or style can be inline, the page only talks to its own API, and no other site can frame it. The session cookie is `HttpOnly`, so no script can read it, and the API refuses changes from other origins ([api.md](api.md#protections)). The test of `web` checks that `index.html` loads every file it needs, and none inline.

### Caching

The files of `assets/` have a hash of their content in their name: browsers keep them for a year (`Cache-Control: public, max-age=31536000, immutable`). `index.html` and the icon are checked at each visit (`no-cache`), which their `ETag` makes cheap: a new version of the dashboard shows at once.

## Working on it

The commands need Node.js 22.12 or newer, which `make install` installs. They check it first with [scripts/check-node.sh](../scripts/check-node.sh), which also refuses the `node` and `npm` of Windows: under WSL, the `PATH` ends with the folders of Windows, and the `npm` of a Node.js for Windows found there runs the scripts in CMD.EXE, which cannot read the files of WSL (`ENOENT ... 'C:\internal\httpapi\openapi.json'`). Install the Node.js of Fedora, which comes first in the `PATH`: `sudo dnf install nodejs npm`. `make web` installs the dependencies again when another `npm` installed them.

```sh
make web        # npm ci when needed, regenerate the client, build web/dist
make web-check  # make web, then tsc and the tests; fails if web/dist or the client are not committed
make web-dev    # live reload on http://localhost:5173
```

`make web-dev` serves the sources with live reload and sends `/api` and `/auth` to the API on `localhost:8080`, so run the API next to it (`go run ./cmd/api`, [api.md](api.md#running-it)). Sign in once on `http://localhost:8080`: cookies do not depend on the port, so the session works on `:5173` too.

Without a GitHub App, create the session `dev-token` of [api.md](api.md#sessions-and-permissions) and a repository with a run ([worker.md](worker.md#try-it)), then type in the console of the browser, on the page of the dashboard:

```js
document.cookie = "bw_session=dev-token; path=/"
```

and reload. Under WSL, the browser of Windows reaches the API on `localhost:8080` directly.

After a change of the API, run `make web`: the client is generated again from `openapi.json`, and the type check shows every page that must follow. Commit `web/dist` and `web/src/schema.d.ts` with the change; `make web-check`, which `make test-all` runs, fails otherwise.

The tests of the dashboard (`npm test` in `web/`, with [Vitest](https://vitest.dev)) cover the formatting of the numbers and dates, the ticks and scales of the charts, and the progress bar.

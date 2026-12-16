// Package httpapi serves the REST API of benchwatch: the repositories a
// user can see, the history of their benchmarks, the runs with their
// verdicts and probable causes, and the settings of a repository.
//
// It also receives the webhooks of the GitHub App, and signs users in with
// GitHub. A delivery is checked against its signature, turned into runs
// and jobs in one transaction, and answered at once: the worker measures
// and publishes the results. A sign-in follows the OAuth web flow with
// PKCE, and the access of the user mirrors their roles on GitHub.
//
// GET /api/runs/{id}/events streams the life of a run as server-sent
// events, for the dashboard. A single PostgreSQL connection in LISTEN per
// process feeds every stream (see store.RunEventsChannel).
//
// With Config.Web, it also serves the dashboard on every path outside
// /api, /auth and /webhooks, with a strict Content-Security-Policy.
//
// With Config.Metrics, it counts the requests by route and status, times
// them, and reports the open event streams, in the Prometheus format.
//
// It only uses the router of the standard library (net/http.ServeMux) and
// its own middlewares: request IDs, structured logs, panic recovery, rate
// limiting, cross-origin protection, request timeouts and session
// authentication. Every error has the same JSON shape, and lists are
// paginated with opaque cursors. The API is described by openapi.json.
package httpapi

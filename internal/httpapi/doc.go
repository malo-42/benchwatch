// Package httpapi serves the REST API of benchwatch: the repositories a
// user can see, the history of their benchmarks, the runs with their
// verdicts and probable causes, and the settings of a repository.
//
// It only uses the router of the standard library (net/http.ServeMux) and
// its own middlewares: request IDs, structured logs, panic recovery, rate
// limiting, cross-origin protection, request timeouts and session
// authentication. Every error has the same JSON shape, and lists are
// paginated with opaque cursors. The API is described by openapi.json.
package httpapi

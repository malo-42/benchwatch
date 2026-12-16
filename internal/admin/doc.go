// Package admin serves what the operators of benchwatch need from the API
// and the worker, on an address of its own that users never reach: the
// metrics in the Prometheus format, the profiles of net/http/pprof and the
// health checks (see docs/operations.md).
//
// Both binaries start it with Serve and Handler, on BENCHWATCH_ADMIN_ADDR.
// Probe and LocalURL let a binary check its own health, which is how the
// Docker images, without curl or wget, run their HEALTHCHECK.
package admin

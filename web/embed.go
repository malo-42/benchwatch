// Package web holds the dashboard of benchwatch: a TypeScript application
// built by Vite from the sources of this folder (see docs/dashboard.md).
//
// The build, dist/, is committed with the sources, so that go build and
// go install need Go only; make web-check verifies that it is up to date.
package web

import (
	"embed"
	"io/fs"
)

// all: keeps the files whose names start with _ or ., which Vite may
// produce for its chunks.
//
//go:embed all:dist
var dist embed.FS

// Dist returns the files of the dashboard: index.html, favicon.svg and the
// assets/ that index.html loads.
func Dist() fs.FS {
	sub, err := fs.Sub(dist, "dist")
	if err != nil {
		panic(err) // dist is embedded when the binary is built: it cannot be missing
	}
	return sub
}

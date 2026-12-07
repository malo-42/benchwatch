package main

import (
	"fmt"
	"runtime/debug"
)

func versionLine(info *debug.BuildInfo) string {
	if info == nil {
		return "bw (devel) (commit unknown, go unknown)"
	}
	version := info.Main.Version
	if version == "" {
		version = "(devel)"
	}
	sha := "unknown"
	modified := false
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			sha = s.Value[:min(7, len(s.Value))]
		}
		if s.Key == "vcs.modified" && s.Value == "true" {
			modified = true
		}
	}
	var dirty string
	if modified {
		dirty = ", modified"
	}
	return fmt.Sprintf("bw %s (commit %s%s, %s)", version, sha, dirty, info.GoVersion)
}

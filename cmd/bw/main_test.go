package main

import (
	"bytes"
	"runtime/debug"
	"strings"
	"testing"
)

func TestRunCommands(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		code      int
		stdout    string
		stderrHas string
		helpOnOut bool
		helpOnErr bool
	}{
		{name: "help", args: []string{"help"}, code: 0, helpOnOut: true},
		{name: "-h", args: []string{"-h"}, code: 0, helpOnOut: true},
		{name: "--help", args: []string{"--help"}, code: 0, helpOnOut: true},
		{name: "no args", args: nil, code: 2, helpOnErr: true},
		{name: "unknown", args: []string{"frob"}, code: 2, stderrHas: "bw: unknown command \"frob\"\n\nUsage: bw <command>", helpOnErr: true},
		{name: "version", args: []string{"version"}, code: 0, stdout: "bw "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), tt.args, &stdout, &stderr)
			if code != tt.code {
				t.Errorf("code = %d, want %d", code, tt.code)
			}
			if tt.helpOnOut && !strings.HasPrefix(stdout.String(), "Usage: bw <command>\n\nCommands:\n  compare   ") {
				t.Errorf("stdout = %q, want the help", stdout.String())
			}
			if tt.helpOnErr && !strings.Contains(stderr.String(), "Usage: bw <command>") {
				t.Errorf("stderr = %q, want the help", stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.stderrHas) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.stderrHas)
			}
			if !strings.HasPrefix(stdout.String(), tt.stdout) {
				t.Errorf("stdout = %q, want prefix %q", stdout.String(), tt.stdout)
			}
		})
	}
}

func TestVersionString(t *testing.T) {
	info := func(settings ...debug.BuildSetting) *debug.BuildInfo {
		return &debug.BuildInfo{GoVersion: "go1.27.4", Main: debug.Module{Version: "v0.1.0"}, Settings: settings}
	}
	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{"commit", info(debug.BuildSetting{Key: "vcs.revision", Value: "bc3134c9f2e1"}), true, "bw v0.1.0 (commit bc3134c, go1.27.4)"},
		{"modified", info(debug.BuildSetting{Key: "vcs.revision", Value: "bc3134c9f2e1"}, debug.BuildSetting{Key: "vcs.modified", Value: "true"}), true,
			"bw v0.1.0 (commit bc3134c, modified, go1.27.4)"},
		{"no revision", info(), true, "bw v0.1.0 (commit unknown, go1.27.4)"},
		{"short revision", info(debug.BuildSetting{Key: "vcs.revision", Value: "bc31"}), true, "bw v0.1.0 (commit unknown, go1.27.4)"},
		{"not ok", nil, false, "bw (unknown version)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionString(tt.info, tt.ok); got != tt.want {
				t.Errorf("versionString() = %q, want %q", got, tt.want)
			}
		})
	}
}

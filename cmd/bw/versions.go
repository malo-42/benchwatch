package main

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/malo-42/benchwatch/internal/workspace"
)

// versions are the two versions of the code prepared by prepareVersions.
type versions struct {
	tmp        string            // temporary directory holding everything
	sub        string            // current directory, relative to the repository root
	base, head workspace.Version // the extracted versions
}

// moduleDirs returns the current directory inside each extracted version.
func (v *versions) moduleDirs() (base, head string) {
	return filepath.Join(v.base.Dir, v.sub), filepath.Join(v.head.Dir, v.sub)
}

// prepareVersions finds the repository root and the current subdirectory,
// expands pr:N (ExpandPR), creates a directory os.MkdirTemp("", "bw-") and
// prepares base then head in it (subdirectories base and head). The
// returned cleanup removes the versions then the temporary directory, even
// if ctx is cancelled; on error, everything already created is removed
// before returning.
func prepareVersions(ctx context.Context, baseSpec, headSpec string, logf func(string, ...any)) (vs *versions, cleanup func(), err error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, nil, err
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return nil, nil, err
	}
	root, err := workspace.Root(ctx, cwd)
	if err != nil {
		return nil, nil, fmt.Errorf("not in a Git repository: %w", err)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return nil, nil, err
	}
	sub, err := filepath.Rel(root, cwd)
	if err != nil {
		return nil, nil, err
	}
	if baseSpec, headSpec, err = workspace.ExpandPR(ctx, root, baseSpec, headSpec); err != nil {
		return nil, nil, err
	}

	tmp, err := os.MkdirTemp("", "bw-")
	if err != nil {
		return nil, nil, err
	}
	// Removals run even if ctx is cancelled, in reverse order of creation.
	clean := context.WithoutCancel(ctx)
	var undo []func()
	cleanup = func() {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
	}
	undo = append(undo, func() {
		if err := os.RemoveAll(tmp); err != nil {
			logf("cleanup: %v", err)
		}
	})
	defer func() {
		if err != nil {
			cleanup()
		}
	}()

	vs = &versions{tmp: tmp, sub: sub}
	for _, side := range []struct {
		spec string
		dst  *workspace.Version
		name string
	}{{baseSpec, &vs.base, "base"}, {headSpec, &vs.head, "head"}} {
		v, err := workspace.Prepare(ctx, root, side.spec, filepath.Join(tmp, side.name))
		if err != nil {
			return nil, nil, err
		}
		*side.dst = v
		undo = append(undo, func() {
			if err := workspace.Remove(clean, root, v); err != nil {
				logf("cleanup: %v", err)
			}
		})
	}
	logf("base %s, head %s", describe(vs.base), describe(vs.head))
	return vs, cleanup, nil
}

// fullHash matches a full commit hash, SHA-1 or SHA-256.
var fullHash = regexp.MustCompile(`\b[0-9a-f]{40}([0-9a-f]{24})?\b`)

// describe returns "HEAD (bc3134c)" for a commit, ". (working tree)" for the
// current files. Full hashes in the spec, as GitHub Actions passes them, are
// shortened to 7 characters, and a spec that is the commit itself is not
// repeated: "6bc1e7b...a1b963e (6bc1e7b)", "a1b963e".
func describe(v workspace.Version) string {
	if v.Commit == "" {
		return v.Spec + " (working tree)"
	}
	short := v.Commit[:min(7, len(v.Commit))]
	spec := fullHash.ReplaceAllStringFunc(v.Spec, func(h string) string { return h[:7] })
	if spec == short {
		return spec
	}
	return fmt.Sprintf("%s (%s)", spec, short)
}

// logger returns a printf-like function writing "bw: <message>" lines.
func logger(w io.Writer) func(string, ...any) {
	return func(format string, a ...any) {
		_, _ = fmt.Fprintf(w, "bw: "+format+"\n", a...)
	}
}

// failure reports err on stderr and returns the exit code: 130 with
// "bw: interrupted" if ctx was cancelled, whatever the error, 2 for any
// other error. failed is false when there is nothing to report.
func failure(ctx context.Context, err error, stderr io.Writer) (code int, failed bool) {
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "bw: interrupted")
		return 130, true
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2, true
	}
	return 0, false
}

// writeJSON writes v as indented JSON followed by a newline.
func writeJSON(w io.Writer, v any) error {
	if err := json.MarshalWrite(w, v, jsontext.WithIndent("  ")); err != nil {
		return err
	}
	_, err := fmt.Fprintln(w)
	return err
}

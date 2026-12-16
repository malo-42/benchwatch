package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"text/tabwriter"

	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/workspace"
)

// compilerReport is the result of "bw compiler", as written by -json.
type compilerReport struct {
	Base    workspace.Version `json:"base"`
	Head    workspace.Version `json:"head"`
	Changes []explain.Change  `json:"changes"`
}

// runCompiler prepares base and head like runCompare, runs CompilerLog in
// the current subdirectory of each version, with a new log per version,
// then ReadDecisions and DiffDecisions. It writes one line per change in a
// tabwriter (0, 0, 2, ' ', 0):
//
//	<Op>  <File>:<Line>  <Func>  <Kind>  <Message, or "cost N" for inline>
//
// then an empty line and "N decision(s) changed". With -json: an object
// {"base", "head", "changes"}. Exit codes: 0, 2 (error), 130.
func runCompiler(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compiler", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: bw compiler [options] [base] [head]")
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "Options:")
		fs.PrintDefaults()
	}
	pkg := fs.String("pkg", "./...", "packages, relative to the current directory")
	asJSON := fs.Bool("json", false, "write the report as JSON instead of a table")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	baseSpec, headSpec, err := workspace.ParseArgs(fs.Args())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2
	}

	rep, err := compilerDiff(ctx, baseSpec, headSpec, *pkg, stderr)
	if code, failed := failure(ctx, err, stderr); failed {
		return code
	}
	if *asJSON {
		err = writeJSON(stdout, rep)
	} else {
		err = writeChanges(stdout, rep.Changes)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2
	}
	return 0
}

// compilerDiff does the work of runCompiler and removes everything it
// created before returning.
func compilerDiff(ctx context.Context, baseSpec, headSpec, pkg string, stderr io.Writer) (rep compilerReport, err error) {
	vs, cleanup, err := prepareVersions(ctx, baseSpec, headSpec, logger(stderr))
	if err != nil {
		return rep, err
	}
	defer cleanup()

	baseMod, headMod := vs.moduleDirs()
	var decisions [2][]explain.Decision
	for i, mod := range []string{baseMod, headMod} {
		// A new log directory per version: a reused path would hit the
		// go build cache and produce no log at all.
		logDir := filepath.Join(vs.tmp, "log", []string{"base", "head"}[i])
		if err := explain.CompilerLog(ctx, mod, pkg, logDir); err != nil {
			return rep, err
		}
		decisions[i], err = explain.ReadDecisions(logDir, mod)
		if err != nil {
			return rep, err
		}
	}
	changes := explain.DiffDecisions(decisions[0], decisions[1])
	if changes == nil {
		changes = []explain.Change{}
	}
	return compilerReport{Base: vs.base, Head: vs.head, Changes: changes}, nil
}

// writeChanges writes one line per change, then the number of changes.
func writeChanges(w io.Writer, changes []explain.Change) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range changes {
		d := c.Decision
		detail := d.Message
		if d.Kind == explain.KindInline {
			detail = fmt.Sprintf("cost %d", d.Cost)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s:%d\t%s\t%s\t%s\n", c.Op, d.File, d.Line, d.Func, d.Kind, detail)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if len(changes) > 0 {
		if _, err := fmt.Fprintln(w); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "%d decision(s) changed\n", len(changes))
	return err
}

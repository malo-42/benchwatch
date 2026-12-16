package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"text/tabwriter"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/workspace"
)

// profileMin is the smallest change of share shown by bw profile (1 point).
const profileMin = 0.01

// profileTables lists the profiles taken by bw profile, in display order.
var profileTables = []struct {
	sampleType string
	title      string
}{
	{explain.SampleCPU, "CPU time · own share of each function"},
	{explain.SampleAllocs, "allocated objects · own share of each function"},
}

// runProfile prepares base and head, compiles the -pkg package of each one,
// then runs RunProfile and LoadProfile for SampleCPU and SampleAllocs,
// announcing each run on stderr ("bw: cpu profile of ParseKV (base)"). It
// writes two tables (DiffShares with min = 0.01), separated by an empty
// line, titled "CPU time · own share of each function" and "allocated
// objects · own share of each function". Columns: FUNCTION BASE HEAD
// DELTA, values "%.1f %" and "%+.1f pts", at most -top rows, in a tabwriter
// (0, 0, 2, ' ', 0). Exit codes: 0, 2 (error), 130.
func runProfile(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("profile", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: bw profile -bench <name> [options] [base] [head]")
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "Options:")
		fs.PrintDefaults()
	}
	name := fs.String("bench", "", "benchmark name, without Benchmark and -N suffix (required)")
	pkg := fs.String("pkg", ".", "package of the benchmark, a single one")
	benchtime := fs.String("benchtime", "1s", "duration of each profiled run")
	top := fs.Int("top", 5, "number of rows of each table")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *name == "" {
		_, _ = fmt.Fprintln(stderr, "bw: -bench is required")
		return 2
	}
	if *top < 1 {
		_, _ = fmt.Fprintln(stderr, "bw: -top must be at least 1")
		return 2
	}
	baseSpec, headSpec, err := workspace.ParseArgs(fs.Args())
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2
	}

	diffs, err := profileDiff(ctx, baseSpec, headSpec, *pkg, *name, *benchtime, stderr)
	if code, failed := failure(ctx, err, stderr); failed {
		return code
	}
	for i, t := range profileTables {
		if i > 0 {
			_, _ = fmt.Fprintln(stdout)
		}
		if err := writeShares(stdout, t.title, diffs[i], *top); err != nil {
			_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
			return 2
		}
	}
	return 0
}

// profileDiff does the work of runProfile and removes everything it created
// before returning. It returns one DiffShares result per profileTables
// entry.
func profileDiff(ctx context.Context, baseSpec, headSpec, pkg, name, benchtime string, stderr io.Writer) ([][]explain.ShareDelta, error) {
	logf := logger(stderr)
	vs, cleanup, err := prepareVersions(ctx, baseSpec, headSpec, logf)
	if err != nil {
		return nil, err
	}
	defer cleanup()

	baseMod, headMod := vs.moduleDirs()
	sides := []struct {
		name, mod string
		bin       bench.Binary
	}{{name: "base", mod: baseMod}, {name: "head", mod: headMod}}
	for i := range sides {
		out := filepath.Join(vs.tmp, "bin", sides[i].name+".test")
		sides[i].bin, err = bench.Compile(ctx, sides[i].mod, pkg, out)
		if err != nil {
			return nil, err
		}
	}

	var diffs [][]explain.ShareDelta
	for _, t := range profileTables {
		var shares [2][]explain.Share
		for i, side := range sides {
			logf("%s profile of %s (%s)", t.sampleType, name, side.name)
			out := filepath.Join(vs.tmp, fmt.Sprintf("%s-%s.pprof", side.name, t.sampleType))
			if err := explain.RunProfile(ctx, side.bin, name, t.sampleType, benchtime, out); err != nil {
				return nil, err
			}
			shares[i], err = explain.LoadProfile(out, t.sampleType)
			if errors.Is(err, explain.ErrEmptyProfile) {
				return nil, fmt.Errorf("%s profile of %s (%s): %w (check that -bench names a benchmark of -pkg, or try a longer -benchtime)", t.sampleType, name, side.name, err)
			}
			if err != nil {
				return nil, fmt.Errorf("%s profile of %s (%s): %w", t.sampleType, name, side.name, err)
			}
		}
		diffs = append(diffs, explain.DiffShares(shares[0], shares[1], profileMin))
	}
	return diffs, nil
}

// writeShares writes a titled table of at most top rows.
func writeShares(w io.Writer, title string, deltas []explain.ShareDelta, top int) error {
	if _, err := fmt.Fprintln(w, title); err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "FUNCTION\tBASE\tHEAD\tDELTA")
	for _, d := range deltas[:min(top, len(deltas))] {
		_, _ = fmt.Fprintf(tw, "%s\t%.1f %%\t%.1f %%\t%+.1f pts\n", d.Func, d.BaseFlat*100, d.HeadFlat*100, d.Delta()*100)
	}
	return tw.Flush()
}

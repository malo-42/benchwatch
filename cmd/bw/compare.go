package main

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/stats"
	"github.com/malo-42/benchwatch/internal/workspace"
)

// compareConfig holds the options of "bw compare".
type compareConfig struct {
	count     int
	bench     string
	benchtime string
	cpu       int
	pkg       string
	alpha     float64
	threshold float64
	timeout   time.Duration
	json      bool
	base      string
	head      string
}

// report is the result of "bw compare", as written by -json.
type report struct {
	Base  workspace.Version `json:"base"`
	Head  workspace.Version `json:"head"`
	Count int               `json:"count"`
	Rows  []bench.Row       `json:"rows"`
}

var errNoCommon = errors.New("no common benchmark between the two versions")

// runCompare reads the options then the specs (ParseArgs), finds the root
// of the repository and the current subdirectory, creates a directory
// os.MkdirTemp("", "bw-"), prepares base then head in it (subdirectories
// base and head), lists the packages of each side (a package missing from
// head is skipped with "bw: <pkg> missing in head, skipped"), compiles each
// pair into bin/base and bin/head, runs Alternate then CompareResults.
// Without any row: error "no common benchmark between the two versions".
// Everything that was created is removed before returning, whatever
// happens. It writes the table (writeTable) or the JSON on stdout, and
// returns the exit code: 0 without regression, 1 with at least one, 2 on
// any error, 130 if ctx was cancelled.
func runCompare(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	cfg, err := parseCompare(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		if !errors.Is(err, errFlagReported) {
			_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		}
		return 2
	}

	rep, err := compare(ctx, cfg, stderr)
	if ctx.Err() != nil {
		_, _ = fmt.Fprintln(stderr, "bw: interrupted")
		return 130
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2
	}

	if cfg.json {
		err = json.MarshalWrite(stdout, rep, jsontext.WithIndent("  "))
		if err == nil {
			_, err = fmt.Fprintln(stdout)
		}
	} else {
		err = writeTable(stdout, rep.Rows)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "bw: %v\n", err)
		return 2
	}
	for _, r := range rep.Rows {
		if r.Verdict == bench.VerdictRegression {
			return 1
		}
	}
	return 0
}

// errFlagReported marks an error already printed by the flag package.
var errFlagReported = errors.New("flag error already reported")

func parseCompare(args []string, stderr io.Writer) (compareConfig, error) {
	var cfg compareConfig
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: bw compare [options] [base] [head]")
		_, _ = fmt.Fprintln(stderr)
		_, _ = fmt.Fprintln(stderr, "Options:")
		fs.PrintDefaults()
	}
	fs.IntVar(&cfg.count, "count", 10, "number of alternating rounds")
	fs.StringVar(&cfg.bench, "bench", ".", "regular expression selecting the benchmarks")
	fs.StringVar(&cfg.benchtime, "benchtime", "", "run time of each benchmark, like 1s or 100x")
	fs.IntVar(&cfg.cpu, "cpu", 0, "GOMAXPROCS and -test.cpu for the benchmarks (0: unset)")
	fs.StringVar(&cfg.pkg, "pkg", "./...", "packages, relative to the current directory")
	fs.Float64Var(&cfg.alpha, "alpha", 0.05, "significance level")
	fs.Float64Var(&cfg.threshold, "threshold", 5, "minimum change in % to report a regression or an improvement")
	fs.DurationVar(&cfg.timeout, "timeout", bench.DefaultRunTimeout, "timeout of each benchmark run")
	fs.BoolVar(&cfg.json, "json", false, "write the report as JSON instead of a table")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, err
		}
		return cfg, errFlagReported
	}
	if cfg.count < stats.MinCompare || cfg.count > stats.MaxSamples {
		return cfg, fmt.Errorf("-count must be between %d and %d", stats.MinCompare, stats.MaxSamples)
	}
	if !(cfg.alpha > 0 && cfg.alpha < 1) {
		return cfg, errors.New("-alpha must be strictly between 0 and 1")
	}
	if cfg.threshold < 0 {
		return cfg, errors.New("-threshold must not be negative")
	}
	if cfg.timeout <= 0 {
		return cfg, errors.New("-timeout must be positive")
	}
	var err error
	cfg.base, cfg.head, err = workspace.ParseArgs(fs.Args())
	return cfg, err
}

// compare does the work of runCompare and removes everything it created
// before returning.
func compare(ctx context.Context, cfg compareConfig, stderr io.Writer) (rep report, err error) {
	logf := func(format string, a ...any) { _, _ = fmt.Fprintf(stderr, "bw: "+format+"\n", a...) }

	cwd, err := os.Getwd()
	if err != nil {
		return rep, err
	}
	if cwd, err = filepath.EvalSymlinks(cwd); err != nil {
		return rep, err
	}
	root, err := workspace.Root(ctx, cwd)
	if err != nil {
		return rep, fmt.Errorf("not in a Git repository: %w", err)
	}
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return rep, err
	}
	sub, err := filepath.Rel(root, cwd)
	if err != nil {
		return rep, err
	}

	tmp, err := os.MkdirTemp("", "bw-")
	if err != nil {
		return rep, err
	}
	// Removals run even if ctx is cancelled, and after the work in any case.
	clean := context.WithoutCancel(ctx)
	defer func() {
		if rmErr := os.RemoveAll(tmp); rmErr != nil {
			logf("cleanup: %v", rmErr)
		}
	}()

	base, err := workspace.Prepare(ctx, root, cfg.base, filepath.Join(tmp, "base"))
	if err != nil {
		return rep, err
	}
	defer func() {
		if rmErr := workspace.Remove(clean, root, base); rmErr != nil {
			logf("cleanup: %v", rmErr)
		}
	}()
	head, err := workspace.Prepare(ctx, root, cfg.head, filepath.Join(tmp, "head"))
	if err != nil {
		return rep, err
	}
	defer func() {
		if rmErr := workspace.Remove(clean, root, head); rmErr != nil {
			logf("cleanup: %v", rmErr)
		}
	}()
	logf("base %s, head %s", describe(base), describe(head))

	baseMod, headMod := filepath.Join(base.Dir, sub), filepath.Join(head.Dir, sub)
	basePkgs, err := bench.ListPackages(ctx, baseMod, cfg.pkg)
	if err != nil {
		return rep, err
	}
	headPkgs, err := bench.ListPackages(ctx, headMod, cfg.pkg)
	if err != nil {
		return rep, err
	}

	var pairs []bench.Pair
	for i, pkg := range basePkgs {
		if !slices.Contains(headPkgs, pkg) {
			logf("%s missing in head, skipped", pkg)
			continue
		}
		name := fmt.Sprintf("%03d.test", i)
		b, err := bench.Compile(ctx, baseMod, pkg, filepath.Join(tmp, "bin", "base", name))
		if err != nil {
			return rep, err
		}
		h, err := bench.Compile(ctx, headMod, pkg, filepath.Join(tmp, "bin", "head", name))
		if err != nil {
			return rep, err
		}
		pairs = append(pairs, bench.Pair{Base: b, Head: h})
	}
	logf("%d package(s) compiled, %d alternating rounds", len(pairs), cfg.count)

	opts := bench.RunOptions{Bench: cfg.bench, BenchTime: cfg.benchtime, Procs: cfg.cpu, Timeout: cfg.timeout}
	baseRes, headRes, err := bench.Alternate(ctx, pairs, cfg.count, opts, func(r int) {
		logf("round %d/%d", r, cfg.count)
	})
	if err != nil {
		return rep, err
	}
	rows := bench.CompareResults(baseRes, headRes, cfg.alpha, cfg.threshold)
	if len(rows) == 0 {
		return rep, errNoCommon
	}
	return report{Base: base, Head: head, Count: cfg.count, Rows: rows}, nil
}

// describe returns "HEAD (bc3134c)" for a commit, ". (working tree)" for the
// current files.
func describe(v workspace.Version) string {
	if v.Commit == "" {
		return v.Spec + " (working tree)"
	}
	return fmt.Sprintf("%s (%s)", v.Spec, v.Commit[:min(7, len(v.Commit))])
}

// verdictOrder is the display order of the verdicts in the table.
var verdictOrder = []string{
	bench.VerdictRegression,
	bench.VerdictImprovement,
	bench.VerdictSmall,
	bench.VerdictSame,
	bench.VerdictUnknown,
}

// writeTable writes the rows sorted stably by verdict (regression,
// improvement, negligible, ~, ?), without modifying rows, in a tabwriter
// (0, 0, 2, ' ', 0). Header: VERDICT PACKAGE BENCHMARK UNIT BASE HEAD DELTA
// P. PACKAGE is the last element of the import path (path.Base). BASE and
// HEAD: "%.4g ± <range>". P: "%.3f", or "-" for the verdict "?". Then an
// empty line and "regressions N · improvements N · negligible N ·
// unchanged N · uncertain N".
func writeTable(w io.Writer, rows []bench.Row) error {
	sorted := slices.Clone(rows)
	slices.SortStableFunc(sorted, func(a, b bench.Row) int {
		return slices.Index(verdictOrder, a.Verdict) - slices.Index(verdictOrder, b.Verdict)
	})

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERDICT\tPACKAGE\tBENCHMARK\tUNIT\tBASE\tHEAD\tDELTA\tP")
	counts := make(map[string]int)
	for _, r := range sorted {
		counts[r.Verdict]++
		p := fmt.Sprintf("%.3f", r.P)
		if r.Verdict == bench.VerdictUnknown {
			p = "-"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.4g ± %s\t%.4g ± %s\t%s\t%s\n",
			r.Verdict, path.Base(r.Package), r.Name, r.Unit,
			r.Base, r.BaseRange, r.Head, r.HeadRange, r.Delta, p)
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nregressions %d · improvements %d · negligible %d · unchanged %d · uncertain %d\n",
		counts[bench.VerdictRegression], counts[bench.VerdictImprovement], counts[bench.VerdictSmall],
		counts[bench.VerdictSame], counts[bench.VerdictUnknown])
	return err
}

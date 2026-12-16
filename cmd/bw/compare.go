package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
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
	markdown  bool
	why       bool
	base      string
	head      string
}

// report is the result of "bw compare", as written by -json.
type report struct {
	Base      workspace.Version `json:"base"`
	Head      workspace.Version `json:"head"`
	Count     int               `json:"count"`
	Rows      []bench.Row       `json:"rows"`
	Why       []explanation     `json:"why,omitzero"`                // one entry per regression row
	Uncovered []string          `json:"uncovered,omitzero"`          // changed functions no benchmark reaches
	Nothing   bool              `json:"nothing_to_measure,omitzero"` // no benchmark is concerned by the changes
}

// explanation holds the probable causes of one regression row.
type explanation struct {
	Package  string            `json:"package"`
	Name     string            `json:"name"`
	Unit     string            `json:"unit"`
	Findings []explain.Finding `json:"findings"`
}

var errNoCommon = errors.New("no common benchmark between the two versions")

// Texts shared by the terminal and Markdown reports.
const (
	textNothing   = "Nothing to measure: no benchmark reaches the changed code."
	textUncovered = "Changed code not covered (approximation): "
	textNoCause   = "no cause found"
)

// runCompare reads the options then the specs (ParseArgs), prepares base
// and head (prepareVersions, which also expands pr:N), checks the guards
// of each common package (modified benchmarks, uncovered code, nothing to
// measure), compiles each pair into bin/base and bin/head, runs Alternate
// then CompareResults, and with -why looks for the probable causes of each
// regression. Without any row: error "no common benchmark between the two
// versions". Everything that was created is removed before returning,
// whatever happens. It writes the text report, the JSON (-json) or the
// Markdown (-markdown) on stdout, and returns the exit code: 0 without
// regression, 1 with at least one, 2 on any error, 130 if ctx was
// cancelled.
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
	if code, failed := failure(ctx, err, stderr); failed {
		return code
	}

	switch {
	case cfg.json:
		err = writeJSON(stdout, rep)
	case cfg.markdown:
		err = writeMarkdown(stdout, rep, os.Getenv("GITHUB_ACTIONS") == "true")
	default:
		err = writeText(stdout, rep)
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
		_, _ = fmt.Fprintln(stderr, "A version is a commit, a branch or a tag, or \".\" for the current files.")
		_, _ = fmt.Fprintln(stderr, "\"A...B\" compares B with its merge base with A, like a pull request, and")
		_, _ = fmt.Fprintln(stderr, "\"pr:N\" compares pull request N with its base. Defaults: base HEAD, head \".\".")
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
	fs.BoolVar(&cfg.markdown, "markdown", false, "write the report as Markdown, for a pull request comment")
	fs.BoolVar(&cfg.why, "why", true, "look for the probable causes of regressions")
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
	if cfg.json && cfg.markdown {
		return cfg, errors.New("-json and -markdown cannot be used together")
	}
	var err error
	cfg.base, cfg.head, err = workspace.ParseArgs(fs.Args())
	return cfg, err
}

// compare does the work of runCompare and removes everything it created
// before returning.
func compare(ctx context.Context, cfg compareConfig, stderr io.Writer) (rep report, err error) {
	logf := logger(stderr)
	vs, cleanup, err := prepareVersions(ctx, cfg.base, cfg.head, logf)
	if err != nil {
		return rep, err
	}
	defer cleanup()
	rep = report{Base: vs.base, Head: vs.head, Count: cfg.count, Rows: []bench.Row{}}

	baseMod, headMod := vs.moduleDirs()
	basePkgs, err := bench.ListPackages(ctx, baseMod, cfg.pkg)
	if err != nil {
		return rep, err
	}
	headPkgs, err := bench.ListPackages(ctx, headMod, cfg.pkg)
	if err != nil {
		return rep, err
	}
	var common []string
	for _, pkg := range basePkgs {
		if !slices.Contains(headPkgs, pkg) {
			logf("%s missing in head, skipped", pkg)
			continue
		}
		common = append(common, pkg)
	}

	g, err := checkGuards(ctx, baseMod, headMod, common, logf)
	if err != nil {
		return rep, err
	}
	rep.Uncovered = g.uncovered
	if !g.measure {
		rep.Nothing = true
		return rep, nil
	}

	pairs := make(map[string]bench.Pair)
	var ordered []bench.Pair
	for i, pkg := range common {
		name := fmt.Sprintf("%03d.test", i)
		b, err := bench.Compile(ctx, baseMod, pkg, filepath.Join(vs.tmp, "bin", "base", name))
		if err != nil {
			return rep, err
		}
		h, err := bench.Compile(ctx, headMod, pkg, filepath.Join(vs.tmp, "bin", "head", name))
		if err != nil {
			return rep, err
		}
		pairs[pkg] = bench.Pair{Base: b, Head: h}
		ordered = append(ordered, pairs[pkg])
	}
	logf("%d package(s) compiled, %d alternating rounds", len(ordered), cfg.count)

	opts := bench.RunOptions{Bench: cfg.bench, BenchTime: cfg.benchtime, Procs: cfg.cpu, Timeout: cfg.timeout}
	baseRes, headRes, err := bench.Alternate(ctx, ordered, cfg.count, opts, func(r int) {
		logf("round %d/%d", r, cfg.count)
	})
	if err != nil {
		return rep, err
	}
	rows := bench.CompareResults(baseRes, headRes, cfg.alpha, cfg.threshold)
	if len(rows) == 0 {
		return rep, errNoCommon
	}
	for i, r := range rows {
		if g.modified(r.Package, benchFunc(r.Name)) {
			rows[i].Verdict = bench.VerdictModified
			rows[i].Note = bench.NoteModified
		}
	}
	rep.Rows = rows

	if cfg.why {
		rep.Why, err = explainRegressions(ctx, vs, pairs, rows, cfg, logf)
		if err != nil {
			return rep, err
		}
	}
	return rep, nil
}

// benchFunc returns the name of the benchmark function of a row, without
// "Benchmark": "Encode/format=json-48" gives "Encode", "ParseKV-4" gives
// "ParseKV".
func benchFunc(fullName string) string {
	if top, _, ok := strings.Cut(fullName, "/"); ok {
		return top
	}
	if i := strings.LastIndexByte(fullName, '-'); i > 0 && isDigits(fullName[i+1:]) {
		return fullName[:i]
	}
	return fullName
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

// verdictOrder is the display order of the verdicts in the table.
var verdictOrder = []string{
	bench.VerdictRegression,
	bench.VerdictImprovement,
	bench.VerdictSmall,
	bench.VerdictSame,
	bench.VerdictUnknown,
	bench.VerdictModified,
}

// sortRows returns a copy of rows sorted stably by verdict.
func sortRows(rows []bench.Row) []bench.Row {
	sorted := slices.Clone(rows)
	slices.SortStableFunc(sorted, func(a, b bench.Row) int {
		return slices.Index(verdictOrder, a.Verdict) - slices.Index(verdictOrder, b.Verdict)
	})
	return sorted
}

// pValue formats the p-value of a row, "-" when there is none.
func pValue(r bench.Row) string {
	if r.Verdict == bench.VerdictUnknown {
		return "-"
	}
	return fmt.Sprintf("%.3f", r.P)
}

// writeTable writes the rows sorted stably by verdict (regression,
// improvement, negligible, ~, ?, modified), without modifying rows, in a
// tabwriter (0, 0, 2, ' ', 0). Header: VERDICT PACKAGE BENCHMARK UNIT BASE
// HEAD DELTA P. PACKAGE is the last element of the import path
// (path.Base). BASE and HEAD: "%.4g ± <range>". P: "%.3f", or "-" for the
// verdict "?". Then an empty line and "regressions N · improvements N ·
// negligible N · unchanged N · uncertain N · modified N".
func writeTable(w io.Writer, rows []bench.Row) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "VERDICT\tPACKAGE\tBENCHMARK\tUNIT\tBASE\tHEAD\tDELTA\tP")
	counts := make(map[string]int)
	for _, r := range sortRows(rows) {
		counts[r.Verdict]++
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%.4g ± %s\t%.4g ± %s\t%s\t%s\n",
			r.Verdict, path.Base(r.Package), r.Name, r.Unit,
			r.Base, r.BaseRange, r.Head, r.HeadRange, r.Delta, pValue(r))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\nregressions %d · improvements %d · negligible %d · unchanged %d · uncertain %d · modified %d\n",
		counts[bench.VerdictRegression], counts[bench.VerdictImprovement], counts[bench.VerdictSmall],
		counts[bench.VerdictSame], counts[bench.VerdictUnknown], counts[bench.VerdictModified])
	return err
}

// writeText writes the terminal report: the table, then the probable causes
// of each regression and the uncovered code; or only "Nothing to measure"
// and the uncovered code.
func writeText(w io.Writer, rep report) error {
	ew := &errWriter{w: w}
	if rep.Nothing {
		ew.println(textNothing)
	} else {
		if err := writeTable(w, rep.Rows); err != nil {
			return err
		}
		for _, e := range rep.Why {
			ew.println()
			ew.printf("Probable causes · %s %s (%s)\n", path.Base(e.Package), e.Name, e.Unit)
			if len(e.Findings) == 0 {
				ew.println("  " + textNoCause)
			}
			for i, f := range e.Findings {
				ew.printf("  %d. %s · %s\n", i+1, f.Kind, findingText(f, func(s string) string { return s }))
			}
		}
		if len(rep.Uncovered) > 0 {
			ew.println()
		}
	}
	if len(rep.Uncovered) > 0 {
		ew.println(textUncovered + strings.Join(rep.Uncovered, ", "))
	}
	return ew.err
}

// findingText returns "file:line · detail" for a compiler finding, or the
// detail alone; code formats the location.
func findingText(f explain.Finding, code func(string) string) string {
	if f.File != "" {
		return fmt.Sprintf("%s · %s", code(fmt.Sprintf("%s:%d", f.File, f.Line)), f.Detail)
	}
	return f.Detail
}

// errWriter remembers the first write error.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) printf(format string, a ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintf(e.w, format, a...)
	}
}

func (e *errWriter) println(a ...any) {
	if e.err == nil {
		_, e.err = fmt.Fprintln(e.w, a...)
	}
}

package bench

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/malo-42/benchwatch/internal/stats"
)

// The verdicts of a report row.
const (
	VerdictUnknown     = "?"           // stats.Compare returned an error
	VerdictSame        = "~"           // the difference is not significant
	VerdictRegression  = "regression"  // significant and at least threshold % worse
	VerdictImprovement = "improvement" // significant and at least threshold % better
	VerdictSmall       = "negligible"  // significant but below the threshold
	VerdictModified    = "modified"    // the benchmark or its testdata changed
)

// NoteModified is the Note of the rows whose verdict is VerdictModified.
const NoteModified = "benchmark modified, comparison not reliable"

// PackageDir returns the absolute directory of the package importPath, with
// "go list -f {{.Dir}} importPath" run in moduleDir by Exec.
//
// PackageDir is Runner{Exec: Exec}.PackageDir.
func PackageDir(ctx context.Context, moduleDir, importPath string) (string, error) {
	return local.PackageDir(ctx, moduleDir, importPath)
}

// PackageDir is the function PackageDir, with r.Exec running the commands.
func (r Runner) PackageDir(ctx context.Context, moduleDir, importPath string) (string, error) {
	out, err := r.Exec(ctx, moduleDir, nil, "go", "list", "-f", "{{.Dir}}", importPath)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CompareUnits are the units compared by CompareResults, in this order.
var CompareUnits = []string{"ns/op", "B/op", "allocs/op"}

// ListPackages returns, in the order of "go list", the import paths of the
// packages matched by pattern (like "./...") that have at least one test
// file (TestGoFiles or XTestGoFiles). go list is run in moduleDir with Exec.
//
// ListPackages is Runner{Exec: Exec}.ListPackages.
func ListPackages(ctx context.Context, moduleDir, pattern string) ([]string, error) {
	return local.ListPackages(ctx, moduleDir, pattern)
}

// ListPackages is the function ListPackages, with r.Exec running the commands.
func (r Runner) ListPackages(ctx context.Context, moduleDir, pattern string) ([]string, error) {
	const format = "{{.ImportPath}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}"
	out, err := r.Exec(ctx, moduleDir, nil, "go", "list", "-f", format, pattern)
	if err != nil {
		return nil, err
	}
	var pkgs []string
	for line := range strings.Lines(string(out)) {
		fields := strings.Split(strings.TrimSpace(line), "\t")
		if len(fields) != 3 {
			continue
		}
		if fields[1] != "0" || fields[2] != "0" {
			pkgs = append(pkgs, fields[0])
		}
	}
	return pkgs, nil
}

// Pair holds the two test binaries of the same package.
type Pair struct{ Base, Head Binary }

// Alternate runs rounds rounds. At the start of round r (from 1), it calls
// progress(r) if progress is not nil. During a round, for each pair in
// order, it runs Run on Base then on Head, with opts and Count forced to 1.
// An ErrNoBenchmarks (the filter matches nothing in this binary) is not an
// error. Any other error stops everything and is wrapped:
// "bench: round 3: <error>".
//
// Alternate is Runner{Exec: Exec}.Alternate.
func Alternate(ctx context.Context, pairs []Pair, rounds int, opts RunOptions, progress func(round int)) (base, head []Result, err error) {
	return local.Alternate(ctx, pairs, rounds, opts, progress)
}

// Alternate is the function Alternate, with r.Exec running the commands.
func (r Runner) Alternate(ctx context.Context, pairs []Pair, rounds int, opts RunOptions, progress func(round int)) (base, head []Result, err error) {
	opts.Count = 1
	runOne := func(bin Binary) ([]Result, error) {
		res, err := r.Run(ctx, bin, opts)
		if errors.Is(err, ErrNoBenchmarks) {
			return nil, nil
		}
		return res, err
	}
	for r := 1; r <= rounds; r++ {
		if progress != nil {
			progress(r)
		}
		for _, p := range pairs {
			b, err := runOne(p.Base)
			if err != nil {
				return nil, nil, fmt.Errorf("bench: round %d: %w", r, err)
			}
			h, err := runOne(p.Head)
			if err != nil {
				return nil, nil, fmt.Errorf("bench: round %d: %w", r, err)
			}
			base = append(base, b...)
			head = append(head, h...)
		}
	}
	return base, head, nil
}

// Row is one line of a comparison report.
type Row struct {
	Package   string  `json:"package"`    // import path
	Name      string  `json:"name"`       // FullName, like ParseKV-4
	Unit      string  `json:"unit"`       // ns/op, B/op or allocs/op
	Base      float64 `json:"base"`       // median of base
	Head      float64 `json:"head"`       // median of head
	BaseRange string  `json:"base_range"` // RangeString of base; "?" if the verdict is "?"
	HeadRange string  `json:"head_range"` // RangeString of head; "?" if the verdict is "?"
	Delta     string  `json:"delta"`      // DeltaString; "?" if the verdict is "?"
	P         float64 `json:"p,omitzero"` // p-value; 0 if the verdict is "?"
	NBase     int     `json:"n_base"`     // number of base measurements
	NHead     int     `json:"n_head"`     // number of head measurements
	Verdict   string  `json:"verdict"`    // one of the Verdict constants
	Note      string  `json:"note,omitzero"`
}

// CompareResults returns one row per package, unit and benchmark present on
// both sides. Order: packages in their order of appearance in base, then
// the units of CompareUnits, then benchmarks in the order of Samples. The
// verdict follows the verdict table; threshold is in %. A benchmark present
// on one side only is ignored.
func CompareResults(base, head []Result, alpha, threshold float64) []Row {
	var pkgs []string
	byPkg := func(results []Result) map[string][]Result {
		m := make(map[string][]Result)
		for _, r := range results {
			m[r.Package] = append(m[r.Package], r)
		}
		return m
	}
	basePkg, headPkg := byPkg(base), byPkg(head)
	seen := make(map[string]bool)
	for _, r := range base {
		if !seen[r.Package] {
			seen[r.Package] = true
			pkgs = append(pkgs, r.Package)
		}
	}

	var rows []Row
	for _, pkg := range pkgs {
		for _, unit := range CompareUnits {
			names, baseValues := Samples(basePkg[pkg], unit)
			_, headValues := Samples(headPkg[pkg], unit)
			for _, name := range names {
				h, ok := headValues[name]
				if !ok {
					continue
				}
				rows = append(rows, compareRow(pkg, name, unit, baseValues[name], h, alpha, threshold))
			}
		}
	}
	return rows
}

func compareRow(pkg, name, unit string, b, h []float64, alpha, threshold float64) Row {
	row := Row{
		Package: pkg, Name: name, Unit: unit,
		Base: finite(stats.Median(b)), Head: finite(stats.Median(h)),
		NBase: len(b), NHead: len(h),
	}
	c, err := stats.Compare(b, h, alpha)
	if err != nil {
		row.BaseRange, row.HeadRange, row.Delta = "?", "?", "?"
		row.Verdict = VerdictUnknown
		row.Note = err.Error()
		return row
	}
	row.BaseRange, row.HeadRange = c.Base.RangeString(), c.Head.RangeString()
	row.Delta = c.DeltaString()
	row.P = c.P
	row.Verdict = verdict(c, threshold)
	return row
}

func verdict(c stats.Comparison, threshold float64) string {
	if !c.Significant() {
		return VerdictSame
	}
	d := c.DeltaPct()
	switch {
	case math.IsNaN(d) && c.Head.Center > c.Base.Center:
		return VerdictRegression
	case math.IsNaN(d):
		return VerdictImprovement
	case d >= threshold:
		return VerdictRegression
	case d <= -threshold:
		return VerdictImprovement
	}
	return VerdictSmall
}

// finite replaces NaN and infinities by 0, since JSON cannot encode them.
// It only matters for rows with the verdict "?".
func finite(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return 0
	}
	return x
}

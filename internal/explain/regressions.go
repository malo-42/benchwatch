package explain

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/malo-42/benchwatch/internal/bench"
)

// Runner runs the commands of an explanation (go build, test binaries)
// with its Exec function. The functions of this package with the same
// names are those of Runner{Exec: bench.Exec}.
type Runner struct {
	Exec bench.ExecFunc
}

// local runs every command on this machine.
var local = Runner{Exec: bench.Exec}

// Explanation holds the probable causes of one regression row.
type Explanation struct {
	Package  string    `json:"package"`
	Name     string    `json:"name"`
	Unit     string    `json:"unit"`
	Findings []Finding `json:"findings"`
}

// Sources are the two versions of a comparison, as Regressions needs them.
type Sources struct {
	BaseModule string                // module directory of base
	HeadModule string                // module directory of head
	Pairs      map[string]bench.Pair // test binaries of both versions, by import path
	Benchtime  string                // duration of each profiled run; empty: "1s"
	WorkDir    string                // directory for compiler logs and profiles, created if needed
}

// profiles holds the profiles of one benchmark in both versions.
type profiles struct {
	head   map[string][]Share      // by sample type
	deltas map[string][]ShareDelta // by sample type
}

// Regressions finds the probable causes of each regression row of rows:
// the compiler decisions of its package that changed (once per package),
// then two profiles per version of its benchmark (once per benchmark, CPU
// then allocated objects), given to Explain. Logs and profiles go to new
// paths under src.WorkDir. An empty profile gives no profile cause, not an
// error. logf, if not nil, reports each step.
//
// Regressions is Runner{Exec: bench.Exec}.Regressions.
func Regressions(ctx context.Context, src Sources, rows []bench.Row, logf func(string, ...any)) ([]Explanation, error) {
	return local.Regressions(ctx, src, rows, logf)
}

// Regressions is the function Regressions, with r.Exec running the
// commands.
func (r Runner) Regressions(ctx context.Context, src Sources, rows []bench.Row, logf func(string, ...any)) ([]Explanation, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	n := 0
	newPath := func(name string) string {
		n++
		return filepath.Join(src.WorkDir, fmt.Sprintf("%03d-%s", n, name))
	}

	changes := make(map[string][]Change)
	profs := make(map[string]profiles)
	why := []Explanation{}
	for _, row := range rows {
		if row.Verdict != bench.VerdictRegression {
			continue
		}
		if _, ok := changes[row.Package]; !ok {
			logf("compiler decisions of %s", row.Package)
			c, err := r.compilerChanges(ctx, src, row.Package, newPath)
			if err != nil {
				return nil, err
			}
			changes[row.Package] = c
		}
		fn := bench.BenchFunc(row.Name)
		key := row.Package + " " + fn
		if _, ok := profs[key]; !ok {
			p, err := r.benchProfiles(ctx, src.Pairs[row.Package], fn, src.Benchtime, newPath, logf)
			if err != nil {
				return nil, err
			}
			profs[key] = p
		}
		st := SampleAllocs
		if row.Unit == "ns/op" {
			st = SampleCPU
		}
		p := profs[key]
		findings := Explain(row.Unit, changes[row.Package], p.head[st], p.deltas[st])
		if findings == nil {
			findings = []Finding{}
		}
		why = append(why, Explanation{Package: row.Package, Name: row.Name, Unit: row.Unit, Findings: findings})
	}
	return why, nil
}

// compilerChanges returns the compiler decisions of pkg that changed.
func (r Runner) compilerChanges(ctx context.Context, src Sources, pkg string, newPath func(string) string) ([]Change, error) {
	var decisions [2][]Decision
	for i, mod := range []string{src.BaseModule, src.HeadModule} {
		dir := newPath("log")
		if err := r.CompilerLog(ctx, mod, pkg, dir); err != nil {
			return nil, err
		}
		var err error
		decisions[i], err = ReadDecisions(dir, mod)
		if err != nil {
			return nil, err
		}
	}
	return DiffDecisions(decisions[0], decisions[1]), nil
}

// benchProfiles takes the CPU and allocation profiles of benchmark fn in
// both versions.
func (r Runner) benchProfiles(ctx context.Context, pair bench.Pair, fn, benchtime string,
	newPath func(string) string, logf func(string, ...any)) (profiles, error) {
	p := profiles{head: make(map[string][]Share), deltas: make(map[string][]ShareDelta)}
	for _, st := range []string{SampleCPU, SampleAllocs} {
		var shares [2][]Share
		for i, bin := range []bench.Binary{pair.Base, pair.Head} {
			side := []string{"base", "head"}[i]
			logf("%s profile of %s (%s)", st, fn, side)
			out := newPath(side + ".pprof")
			if err := r.RunProfile(ctx, bin, fn, st, benchtime, out); err != nil {
				return p, err
			}
			s, err := LoadProfile(out, st)
			if err != nil && !errors.Is(err, ErrEmptyProfile) {
				return p, err
			}
			shares[i] = s
		}
		p.head[st] = shares[1]
		p.deltas[st] = DiffShares(shares[0], shares[1], 0)
	}
	return p, nil
}

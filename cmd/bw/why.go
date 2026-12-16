package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
)

// whyBenchtime is the duration of each profiled run when -benchtime is
// not set: long enough for a CPU profile to hold samples.
const whyBenchtime = "1s"

// profiles holds the profiles of one benchmark in both versions.
type profiles struct {
	head   map[string][]explain.Share      // by sample type
	deltas map[string][]explain.ShareDelta // by sample type
}

// explainRegressions finds the probable causes of each regression row: the
// compiler decisions of its package (once per package, a new log directory
// per call), then two profiles per version (once per benchmark, CPU then
// allocated objects). An empty profile gives an empty list, not an error.
func explainRegressions(ctx context.Context, vs *versions, pairs map[string]bench.Pair, rows []bench.Row,
	cfg compareConfig, logf func(string, ...any)) ([]explanation, error) {
	baseMod, headMod := vs.moduleDirs()
	benchtime := cfg.benchtime
	if benchtime == "" {
		benchtime = whyBenchtime
	}
	n := 0
	newPath := func(name string) string {
		n++
		return filepath.Join(vs.tmp, "why", fmt.Sprintf("%03d-%s", n, name))
	}

	changes := make(map[string][]explain.Change)
	profs := make(map[string]profiles)
	var why []explanation
	for _, r := range rows {
		if r.Verdict != bench.VerdictRegression {
			continue
		}
		if _, ok := changes[r.Package]; !ok {
			logf("compiler decisions of %s", r.Package)
			c, err := compilerChanges(ctx, baseMod, headMod, r.Package, newPath)
			if err != nil {
				return nil, err
			}
			changes[r.Package] = c
		}
		fn := benchFunc(r.Name)
		key := r.Package + " " + fn
		if _, ok := profs[key]; !ok {
			p, err := benchProfiles(ctx, pairs[r.Package], fn, benchtime, newPath, logf)
			if err != nil {
				return nil, err
			}
			profs[key] = p
		}
		st := explain.SampleAllocs
		if r.Unit == "ns/op" {
			st = explain.SampleCPU
		}
		p := profs[key]
		why = append(why, explanation{
			Package:  r.Package,
			Name:     r.Name,
			Unit:     r.Unit,
			Findings: nonNil(explain.Explain(r.Unit, changes[r.Package], p.head[st], p.deltas[st])),
		})
	}
	return why, nil
}

func nonNil(f []explain.Finding) []explain.Finding {
	if f == nil {
		return []explain.Finding{}
	}
	return f
}

// compilerChanges returns the compiler decisions of pkg that changed.
func compilerChanges(ctx context.Context, baseMod, headMod, pkg string, newPath func(string) string) ([]explain.Change, error) {
	var decisions [2][]explain.Decision
	for i, mod := range []string{baseMod, headMod} {
		dir := newPath("log")
		if err := explain.CompilerLog(ctx, mod, pkg, dir); err != nil {
			return nil, err
		}
		var err error
		decisions[i], err = explain.ReadDecisions(dir, mod)
		if err != nil {
			return nil, err
		}
	}
	return explain.DiffDecisions(decisions[0], decisions[1]), nil
}

// benchProfiles takes the CPU and allocation profiles of benchmark fn in
// both versions.
func benchProfiles(ctx context.Context, pair bench.Pair, fn, benchtime string,
	newPath func(string) string, logf func(string, ...any)) (profiles, error) {
	p := profiles{head: make(map[string][]explain.Share), deltas: make(map[string][]explain.ShareDelta)}
	for _, st := range []string{explain.SampleCPU, explain.SampleAllocs} {
		var shares [2][]explain.Share
		for i, bin := range []bench.Binary{pair.Base, pair.Head} {
			side := []string{"base", "head"}[i]
			logf("%s profile of %s (%s)", st, fn, side)
			out := newPath(side + ".pprof")
			if err := explain.RunProfile(ctx, bin, fn, st, benchtime, out); err != nil {
				return p, err
			}
			s, err := explain.LoadProfile(out, st)
			if err != nil && !errors.Is(err, explain.ErrEmptyProfile) {
				return p, err
			}
			shares[i] = s
		}
		p.head[st] = shares[1]
		p.deltas[st] = explain.DiffShares(shares[0], shares[1], 0)
	}
	return p, nil
}

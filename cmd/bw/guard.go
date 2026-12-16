package main

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
)

// guards is what checkGuards found before anything is compiled.
type guards struct {
	measure   bool                       // at least one rule says there is something to measure
	allBench  map[string]bool            // packages whose testdata changed: every benchmark is modified
	benchmark map[string]map[string]bool // modified benchmark functions (without "Benchmark") per package
	uncovered []string                   // changed functions reached by no benchmark: "panier.Export"
}

// modified reports whether the benchmark function fn of pkg was modified.
func (g guards) modified(pkg, fn string) bool {
	return g.allBench[pkg] || g.benchmark[pkg][fn]
}

// checkGuards applies the rules of bw compare to each common package, in
// the module directory of each version, before compiling:
//
//  1. a Benchmark function changed, or the testdata directory changed: its
//     rows (all the rows of the package for testdata) will be "modified",
//     and there is something to measure;
//  2. a changed function (outside tests) is reached by a benchmark of head,
//     or is a type, var or const block ("decl:"): something to measure;
//  3. a changed function reached by no benchmark is listed as uncovered;
//  4. the rest of the module (SameOutside, compared packages skipped)
//     changed: something to measure.
func checkGuards(ctx context.Context, baseMod, headMod string, pkgs []string, logf func(string, ...any)) (guards, error) {
	g := guards{allBench: make(map[string]bool), benchmark: make(map[string]map[string]bool)}
	var skip []string
	for _, pkg := range pkgs {
		baseDir, err := bench.PackageDir(ctx, baseMod, pkg)
		if err != nil {
			return g, err
		}
		headDir, err := bench.PackageDir(ctx, headMod, pkg)
		if err != nil {
			return g, err
		}
		rel, err := filepath.Rel(headMod, headDir)
		if err != nil {
			return g, err
		}
		skip = append(skip, filepath.ToSlash(rel))

		// Rule 1: modified benchmarks.
		changedTests, err := changedFuncs(baseDir, headDir, true)
		if err != nil {
			return g, err
		}
		for _, name := range changedTests {
			if fn, ok := strings.CutPrefix(name, "Benchmark"); ok {
				if g.benchmark[pkg] == nil {
					g.benchmark[pkg] = make(map[string]bool)
				}
				g.benchmark[pkg][fn] = true
				g.measure = true
			}
		}
		same, err := explain.SameTree(filepath.Join(baseDir, "testdata"), filepath.Join(headDir, "testdata"))
		if err != nil {
			return g, err
		}
		if !same {
			g.allBench[pkg] = true
			g.measure = true
		}

		// Rules 2 and 3: changed code, covered or not.
		changed, err := changedFuncs(baseDir, headDir, false)
		if err != nil {
			return g, err
		}
		var funcs []string
		for _, name := range changed {
			if strings.HasPrefix(name, "decl:") {
				g.measure = true
			} else {
				funcs = append(funcs, name)
			}
		}
		if len(funcs) == 0 {
			continue
		}
		reach, err := explain.Reach(ctx, headMod, pkg)
		if err != nil {
			if ctx.Err() != nil {
				return g, err
			}
			logf("call graph of %s: %v; measuring anyway", pkg, err)
			g.measure = true
			continue
		}
		reached := make(map[string]bool)
		for _, names := range reach {
			for _, n := range names {
				reached[n] = true
			}
		}
		for _, fn := range funcs {
			if reached[fn] {
				g.measure = true
			} else {
				g.uncovered = append(g.uncovered, path.Base(pkg)+"."+fn)
			}
		}
	}

	// Rule 4: anything else in the module may influence every benchmark.
	same, err := explain.SameOutside(baseMod, headMod, skip)
	if err != nil {
		return g, err
	}
	if !same {
		g.measure = true
	}
	return g, nil
}

// changedFuncs returns the declarations of the package changed between the
// two directories, test files or not.
func changedFuncs(baseDir, headDir string, tests bool) ([]string, error) {
	base, err := explain.PackageSources(baseDir, tests)
	if err != nil {
		return nil, err
	}
	head, err := explain.PackageSources(headDir, tests)
	if err != nil {
		return nil, err
	}
	return explain.ChangedFuncs(base, head), nil
}

package main

import (
	"context"
	"path/filepath"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
)

// explainRegressions finds the probable causes of each regression row with
// explain.Regressions, which writes its logs and profiles under vs.tmp.
func explainRegressions(ctx context.Context, vs *versions, pairs map[string]bench.Pair, rows []bench.Row,
	cfg compareConfig, logf func(string, ...any)) ([]explanation, error) {
	baseMod, headMod := vs.moduleDirs()
	return explain.Regressions(ctx, explain.Sources{
		BaseModule: baseMod,
		HeadModule: headMod,
		Pairs:      pairs,
		Benchtime:  cfg.benchtime,
		WorkDir:    filepath.Join(vs.tmp, "why"),
	}, rows, logf)
}

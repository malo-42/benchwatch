package main

import (
	"bytes"
	"testing"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
	"github.com/malo-42/benchwatch/internal/workspace"
)

// sampleReport is a report with one regression explained by two causes.
func sampleReport() report {
	return report{
		Base:  workspace.Version{Spec: "main", Commit: "242fe69a0c8e1d1b5f0d7d0a1d2c3b4a5f6e7d8c"},
		Head:  workspace.Version{Spec: workspace.WorkingTree},
		Count: 10,
		Rows: []bench.Row{
			{Package: "example.com/panier", Name: "Join-4", Unit: "ns/op", Base: 100.6, Head: 102.2, BaseRange: "7%", HeadRange: "4%", Delta: "~", P: 0.739, Verdict: bench.VerdictSame},
			{Package: "example.com/panier", Name: "Total-4", Unit: "ns/op", Base: 23.02, Head: 119.4, BaseRange: "22%", HeadRange: "10%", Delta: "+418.68%", P: 0.0001, Verdict: bench.VerdictRegression},
		},
		Why: []explanation{{
			Package: "example.com/panier", Name: "Total-4", Unit: "ns/op",
			Findings: []explain.Finding{
				{Kind: explain.FindingCompiler, File: "panier.go", Line: 9, Func: "Total", Detail: "Total is no longer inlined (function too complex: cost 92 exceeds budget 80)", Score: 0.72},
				{Kind: explain.FindingProfile, Func: "strings.genSplit", Detail: "46% in strings.genSplit (17% before)", Score: 0.29},
			},
		}},
		Uncovered: []string{"panier.Export"},
	}
}

func TestWriteMarkdown(t *testing.T) {
	tests := []struct {
		name string
		rep  report
		ci   bool
		want string
	}{
		{
			name: "no row",
			rep:  report{Base: workspace.Version{Spec: "HEAD", Commit: "bc3134c9"}, Head: workspace.Version{Spec: "."}, Count: 4},
			want: "## benchwatch\n\nBase `HEAD (bc3134c)`, head `. (working tree)`, 4 alternating rounds.\n\nNo significant difference.\n",
		},
		{
			name: "regression with two causes",
			rep:  sampleReport(),
			ci:   true,
			want: "## benchwatch\n\n" +
				"Base `main (242fe69)`, head `. (working tree)`, 10 alternating rounds.\n\n" +
				"> CI machines are noisy: trust `allocs/op` first, it depends almost only on the code.\n\n" +
				"| Verdict | Benchmark | Unit | Base | Head | Delta | p |\n" +
				"|---|---|---|---|---|---|---|\n" +
				"| **regression** | `Total-4` | ns/op | 23.02 ± 22% | 119.4 ± 10% | +418.68% | 0.000 |\n\n" +
				"**Probable causes · `Total-4` (ns/op)**\n\n" +
				"- compiler · `panier.go:9` · Total is no longer inlined (function too complex: cost 92 exceeds budget 80)\n" +
				"- profile · 46% in strings.genSplit (17% before)\n\n" +
				"Changed code not covered (approximation): `panier.Export`\n",
		},
		{
			name: "nothing to measure",
			rep:  report{Base: workspace.Version{Spec: "HEAD", Commit: "bc3134c9"}, Head: workspace.Version{Spec: "."}, Count: 10, Nothing: true, Uncovered: []string{"panier.Export", "panier.Import"}},
			want: "## benchwatch\n\nBase `HEAD (bc3134c)`, head `. (working tree)`, 10 alternating rounds.\n\n" +
				textNothing + "\n\nChanged code not covered (approximation): `panier.Export`, `panier.Import`\n",
		},
		{
			name: "regression without cause",
			rep: report{
				Base: workspace.Version{Spec: "HEAD", Commit: "bc3134c9"}, Head: workspace.Version{Spec: "."}, Count: 10,
				Rows: sampleReport().Rows[1:],
				Why:  []explanation{{Package: "example.com/panier", Name: "Total-4", Unit: "ns/op", Findings: []explain.Finding{}}},
			},
			want: "## benchwatch\n\nBase `HEAD (bc3134c)`, head `. (working tree)`, 10 alternating rounds.\n\n" +
				"| Verdict | Benchmark | Unit | Base | Head | Delta | p |\n" +
				"|---|---|---|---|---|---|---|\n" +
				"| **regression** | `Total-4` | ns/op | 23.02 ± 22% | 119.4 ± 10% | +418.68% | 0.000 |\n\n" +
				"**Probable causes · `Total-4` (ns/op)**\n\n" +
				"- no cause found\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := writeMarkdown(&buf, tt.rep, tt.ci); err != nil {
				t.Fatal(err)
			}
			if buf.String() != tt.want {
				t.Errorf("markdown =\n%s\nwant\n%s", buf.String(), tt.want)
			}
		})
	}
}

func TestWriteText(t *testing.T) {
	var buf bytes.Buffer
	if err := writeText(&buf, sampleReport()); err != nil {
		t.Fatal(err)
	}
	want := `VERDICT     PACKAGE  BENCHMARK  UNIT   BASE         HEAD         DELTA     P
regression  panier   Total-4    ns/op  23.02 ± 22%  119.4 ± 10%  +418.68%  0.000
~           panier   Join-4     ns/op  100.6 ± 7%   102.2 ± 4%   ~         0.739

regressions 1 · improvements 0 · negligible 0 · unchanged 1 · uncertain 0 · modified 0

Probable causes · panier Total-4 (ns/op)
  1. compiler · panier.go:9 · Total is no longer inlined (function too complex: cost 92 exceeds budget 80)
  2. profile · 46% in strings.genSplit (17% before)

Changed code not covered (approximation): panier.Export
`
	if buf.String() != want {
		t.Errorf("text =\n%s\nwant\n%s", buf.String(), want)
	}

	buf.Reset()
	nothing := report{Nothing: true, Uncovered: []string{"panier.Export"}}
	if err := writeText(&buf, nothing); err != nil {
		t.Fatal(err)
	}
	want = textNothing + "\n" + textUncovered + "panier.Export\n"
	if buf.String() != want {
		t.Errorf("text =\n%s\nwant\n%s", buf.String(), want)
	}
}

func TestDescribe(t *testing.T) {
	const base = "6bc1e7b6a441aca26807c3f948c019f83accf53c"
	const head = "a1b963e25d21fd8fdf0e3debee87209534cd7e5f"
	tests := []struct {
		v    workspace.Version
		want string
	}{
		{workspace.Version{Spec: "HEAD", Commit: base}, "HEAD (6bc1e7b)"},
		{workspace.Version{Spec: "."}, ". (working tree)"},
		{workspace.Version{Spec: head, Commit: head}, "a1b963e"},
		{workspace.Version{Spec: base + "..." + head, Commit: base}, "6bc1e7b...a1b963e (6bc1e7b)"},
		{workspace.Version{Spec: "deadbeef", Commit: head}, "deadbeef (a1b963e)"},
	}
	for _, tt := range tests {
		if got := describe(tt.v); got != tt.want {
			t.Errorf("describe(%+v) = %q, want %q", tt.v, got, tt.want)
		}
	}
}

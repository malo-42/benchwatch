package main

import (
	"io"
	"strings"

	"github.com/malo-42/benchwatch/internal/bench"
)

// Texts of the Markdown report.
const (
	mdCINote   = "> CI machines are noisy: trust `allocs/op` first, it depends almost only on the code."
	mdNoChange = "No significant difference."
)

// writeMarkdown writes "## benchwatch", an empty line, then "Base `<b>`,
// head `<h>`, N alternating rounds." (describe). If ci: a quote "> CI
// machines are noisy: trust `allocs/op` first, it depends almost only on
// the code.". Then the table | Verdict | Benchmark | Unit | Base | Head |
// Delta | p |, verdict in bold, name in backquotes, without the "~" rows,
// sorted like writeTable; without any row: "No significant difference.".
// Then "**Probable causes · `ParseKV-4` (ns/op)**" and a "-" list. Nothing
// to measure and uncovered code are reported like in the terminal, names in
// backquotes.
func writeMarkdown(w io.Writer, rep report, ci bool) error {
	ew := &errWriter{w: w}
	ew.println("## benchwatch")
	ew.println()
	ew.printf("Base `%s`, head `%s`, %d alternating rounds.\n", describe(rep.Base), describe(rep.Head), rep.Count)
	if ci {
		ew.println()
		ew.println(mdCINote)
	}
	ew.println()

	if rep.Nothing {
		ew.println(textNothing)
	} else {
		var shown []bench.Row
		for _, r := range sortRows(rep.Rows) {
			if r.Verdict != bench.VerdictSame {
				shown = append(shown, r)
			}
		}
		if len(shown) == 0 {
			ew.println(mdNoChange)
		} else {
			ew.println("| Verdict | Benchmark | Unit | Base | Head | Delta | p |")
			ew.println("|---|---|---|---|---|---|---|")
			for _, r := range shown {
				ew.printf("| **%s** | `%s` | %s | %.4g ± %s | %.4g ± %s | %s | %s |\n",
					r.Verdict, r.Name, r.Unit, r.Base, r.BaseRange, r.Head, r.HeadRange, r.Delta, pValue(r))
			}
		}
		for _, e := range rep.Why {
			ew.println()
			ew.printf("**Probable causes · `%s` (%s)**\n", e.Name, e.Unit)
			ew.println()
			if len(e.Findings) == 0 {
				ew.println("- " + textNoCause)
			}
			for _, f := range e.Findings {
				ew.printf("- %s · %s\n", f.Kind, findingText(f, func(s string) string { return "`" + s + "`" }))
			}
		}
	}
	if len(rep.Uncovered) > 0 {
		quoted := make([]string, len(rep.Uncovered))
		for i, u := range rep.Uncovered {
			quoted[i] = "`" + u + "`"
		}
		ew.println()
		ew.println(textUncovered + strings.Join(quoted, ", "))
	}
	return ew.err
}

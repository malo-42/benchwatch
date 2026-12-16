package main

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/queue"
	"github.com/malo-42/benchwatch/internal/store"
)

// checkName is the name of the check runs of benchwatch on GitHub.
const checkName = "benchwatch"

const (
	// maxRows is the number of comparisons shown in a report: the most
	// important first.
	maxRows = 100
	// maxCauses is the number of probable causes shown for a regression.
	maxCauses = 3
)

// verdictOrder is the display order of the verdicts, like in bw compare.
var verdictOrder = []string{
	bench.VerdictRegression, bench.VerdictImprovement, bench.VerdictSmall,
	bench.VerdictSame, bench.VerdictUnknown, bench.VerdictModified,
}

// results is what a done run measured.
type results struct {
	run         store.Run
	rounds      int
	comparisons []store.Comparison
	findings    map[int64][]store.Finding // by comparison
}

// short returns the first 7 characters of a commit hash.
func short(sha string) string {
	return sha[:min(7, len(sha))]
}

// checkRun returns the check run that shows the state of a run. A done
// run carries its report, body; a regression makes the check fail.
func checkRun(run store.Run, rounds int, title, body string, regressions int) github.CheckRun {
	c := github.CheckRun{Name: checkName, HeadSHA: run.CommitSHA, ExternalID: fmt.Sprint(run.ID)}
	base := "its base"
	if run.BaseSHA != nil {
		base = "`" + short(*run.BaseSHA) + "`"
	}
	switch run.Status {
	case "waiting":
		c.Status = github.CheckQueued
		c.Output = github.CheckOutput{
			Title: "Waiting for approval",
			Summary: "This pull request comes from a fork: benchwatch runs its code only once a maintainer approves it.\n\n" +
				"A maintainer approves this commit by adding the label `" + queue.ApprovalLabel + "` to the pull request. " +
				"The label approves one commit: for a later one, remove it and add it again.",
		}
	case "queued":
		c.Status = github.CheckQueued
		c.Output = github.CheckOutput{Title: "Queued", Summary: fmt.Sprintf("`%s` waits for a worker, to be measured against %s.", short(run.CommitSHA), base)}
	case "running":
		c.Status, c.StartedAt = github.CheckInProgress, run.StartedAt
		c.Output = github.CheckOutput{Title: "Measuring", Summary: fmt.Sprintf(
			"Measuring `%s` against %s, %d alternating rounds.", short(run.CommitSHA), base, rounds)}
	case "done":
		c.Conclusion, c.StartedAt, c.CompletedAt = github.ConclusionSuccess, run.StartedAt, run.FinishedAt
		if regressions > 0 {
			c.Conclusion = github.ConclusionFailure
		}
		c.Output = github.CheckOutput{Title: title, Summary: body}
	case "cancelled":
		c.Conclusion, c.CompletedAt = github.ConclusionCancelled, run.FinishedAt
		c.Output = github.CheckOutput{Title: "Cancelled", Summary: "Not measured: " + run.Error + "."}
	default: // failed
		c.Conclusion, c.StartedAt, c.CompletedAt = github.ConclusionNeutral, run.StartedAt, run.FinishedAt
		fence := "```"
		for strings.Contains(run.Error, fence) {
			fence += "`"
		}
		c.Output = github.CheckOutput{Title: "Could not measure", Summary: fmt.Sprintf(
			"benchwatch could not measure `%s` against %s:\n\n%s\n%s\n%s", short(run.CommitSHA), base, fence, run.Error, fence)}
	}
	c.Output.Summary = truncate(c.Output.Summary, github.MaxCheckText)
	return c
}

// report returns the title and the Markdown report of a done run, and its
// number of regressions: the verdict first, then the table of the
// comparisons that changed, then the probable causes of the regressions.
// The check run shows the report under its title; the comment adds a
// heading (see comment).
func report(r results) (title, body string, regressions int) {
	count := make(map[string]int)
	for _, c := range r.comparisons {
		count[c.Verdict]++
	}
	regressions = count[bench.VerdictRegression]
	title = verdictTitle(regressions, count[bench.VerdictImprovement])

	var b strings.Builder
	fmt.Fprintf(&b, "**%s** · `%s` against `%s`, %d alternating rounds, %s.\n\n",
		title, short(r.run.CommitSHA), short(deref(r.run.BaseSHA)), r.rounds, r.run.GoVersion)

	shown := slices.DeleteFunc(slices.Clone(r.comparisons), func(c store.Comparison) bool {
		return c.Verdict == bench.VerdictSame
	})
	slices.SortStableFunc(shown, func(a, b store.Comparison) int {
		return slices.Index(verdictOrder, a.Verdict) - slices.Index(verdictOrder, b.Verdict)
	})
	if len(shown) == 0 {
		b.WriteString("No significant difference.\n")
	} else {
		writeTable(&b, shown)
	}
	var notes []string
	switch n := count[bench.VerdictSame]; {
	case n == 1:
		notes = append(notes, "1 comparison without a significant difference is not shown.")
	case n > 1:
		notes = append(notes, fmt.Sprintf("%d comparisons without a significant difference are not shown.", n))
	}
	if count[bench.VerdictModified] > 0 {
		notes = append(notes, "modified: "+bench.NoteModified+".")
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "\n_%s_\n", n)
	}

	for _, c := range shown {
		if c.Verdict != bench.VerdictRegression {
			continue
		}
		fmt.Fprintf(&b, "\n**Probable causes · `%s` (%s)**\n\n", c.Benchmark, c.Unit)
		fs := r.findings[c.ID]
		if len(fs) == 0 {
			b.WriteString("- no cause found\n")
		}
		for _, f := range fs[:min(len(fs), maxCauses)] {
			if f.File != "" {
				fmt.Fprintf(&b, "- %s · `%s:%d` · %s\n", f.Kind, f.File, f.Line, f.Detail)
			} else {
				fmt.Fprintf(&b, "- %s · %s\n", f.Kind, f.Detail)
			}
		}
	}
	return title, truncate(b.String(), github.MaxCheckText), regressions
}

// comment returns the comment of a pull request for the report of its
// latest run, with a link to the run on the dashboard, details, if any.
func comment(body, details string) string {
	footer := "Updated for each new commit of the pull request."
	if details != "" {
		footer = "Updated for each new commit of the pull request · [details](" + details + ")"
	}
	return truncate("## benchwatch\n\n"+body+"\n<sub>"+footer+"</sub>\n", github.MaxCheckText)
}

// verdictTitle sums up a run in a few words: "2 regressions, 1
// improvement", "No regression".
func verdictTitle(regressions, improvements int) string {
	plural := func(n int, word string) string {
		if n == 1 {
			return "1 " + word
		}
		return fmt.Sprintf("%d %ss", n, word)
	}
	switch {
	case regressions > 0 && improvements > 0:
		return plural(regressions, "regression") + ", " + plural(improvements, "improvement")
	case regressions > 0:
		return plural(regressions, "regression")
	case improvements > 0:
		return "No regression, " + plural(improvements, "improvement")
	default:
		return "No regression"
	}
}

// writeTable writes the comparisons as a Markdown table, at most maxRows
// of them. The package column only shows when there are several packages.
func writeTable(b *strings.Builder, cs []store.Comparison) {
	packages := make(map[string]bool)
	for _, c := range cs {
		packages[c.Package] = true
	}
	withPkg := len(packages) > 1
	if withPkg {
		b.WriteString("| Verdict | Package | Benchmark | Unit | Base | Head | Delta | p |\n|---|---|---|---|---|---|---|---|\n")
	} else {
		b.WriteString("| Verdict | Benchmark | Unit | Base | Head | Delta | p |\n|---|---|---|---|---|---|---|\n")
	}
	for _, c := range cs[:min(len(cs), maxRows)] {
		verdict := c.Verdict
		if verdict == bench.VerdictRegression || verdict == bench.VerdictImprovement {
			verdict = "**" + verdict + "**"
		}
		delta, p := "-", "-"
		if c.DeltaPct != nil {
			delta = fmt.Sprintf("%+.1f%%", *c.DeltaPct)
		}
		switch {
		case c.PValue == nil:
		case *c.PValue < 0.001:
			p = "<0.001"
		default:
			p = fmt.Sprintf("%.3f", *c.PValue)
		}
		pkg := ""
		if withPkg {
			pkg = " `" + path.Base(c.Package) + "` |"
		}
		fmt.Fprintf(b, "| %s |%s `%s` | %s | %.4g | %.4g | %s | %s |\n", verdict, pkg, c.Benchmark, c.Unit, c.BaseMedian, c.HeadMedian, delta, p)
	}
	if len(cs) > maxRows {
		fmt.Fprintf(b, "\n_%d more comparisons are not shown._\n", len(cs)-maxRows)
	}
}

// truncate cuts s to at most n bytes, on a character boundary, with a
// note at the end if it was cut.
func truncate(s string, n int) string {
	const note = "\n\n_The report was cut: it is too long for GitHub._\n"
	if len(s) <= n {
		return s
	}
	cut := n - len(note)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + note
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/malo-42/benchwatch/internal/github"
	"github.com/malo-42/benchwatch/internal/store"
)

func float(v float64) *float64 { return &v }

func TestReport(t *testing.T) {
	base := strings.Repeat("0a1b2c3d", 5)
	r := results{
		run:    store.Run{ID: 3, CommitSHA: strings.Repeat("9f8e7d6c", 5), BaseSHA: &base, GoVersion: "go1.27.4", Status: "done"},
		rounds: 10,
		comparisons: []store.Comparison{
			{ID: 1, Package: "github.com/acme/parser/kv", Benchmark: "Split-8", Unit: "ns/op", BaseMedian: 50, HeadMedian: 50.1, DeltaPct: float(0.2), PValue: float(0.6), Verdict: "~"},
			{ID: 2, Package: "github.com/acme/parser", Benchmark: "ParseKV-8", Unit: "allocs/op", BaseMedian: 3, HeadMedian: 4, DeltaPct: float(33.3333), PValue: float(0.000123), Verdict: "regression"},
			{ID: 3, Package: "github.com/acme/parser/kv", Benchmark: "Keep-8", Unit: "ns/op", BaseMedian: 12, HeadMedian: 13, Verdict: "modified"},
			{ID: 4, Package: "github.com/acme/parser", Benchmark: "Encode-8", Unit: "ns/op", BaseMedian: 1234.5678, HeadMedian: 1000, DeltaPct: float(-19), PValue: float(0.002), Verdict: "improvement"},
			{ID: 5, Package: "github.com/acme/parser", Benchmark: "ParseKV-8", Unit: "ns/op", BaseMedian: 100, HeadMedian: 118, DeltaPct: float(18), PValue: float(0.002), Verdict: "regression"},
		},
		findings: map[int64][]store.Finding{
			5: {
				{Kind: "compiler", File: "kv.go", Line: 42, Detail: "key escapes to heap"},
				{Kind: "profile", Detail: "61% in strings.genSplit (22% before)"},
				{Kind: "profile", Detail: "third"},
				{Kind: "profile", Detail: "fourth, not shown"},
			},
		},
	}
	title, body, regressions := report(r)
	if title != "2 regressions, 1 improvement" || regressions != 2 {
		t.Errorf("title %q, %d regressions", title, regressions)
	}
	want := "**2 regressions, 1 improvement** · `9f8e7d6` against `0a1b2c3`, 10 alternating rounds, go1.27.4.\n" +
		"\n" +
		"| Verdict | Package | Benchmark | Unit | Base | Head | Delta | p |\n" +
		"|---|---|---|---|---|---|---|---|\n" +
		"| **regression** | `parser` | `ParseKV-8` | allocs/op | 3 | 4 | +33.3% | <0.001 |\n" +
		"| **regression** | `parser` | `ParseKV-8` | ns/op | 100 | 118 | +18.0% | 0.002 |\n" +
		"| **improvement** | `parser` | `Encode-8` | ns/op | 1235 | 1000 | -19.0% | 0.002 |\n" +
		"| modified | `kv` | `Keep-8` | ns/op | 12 | 13 | - | - |\n" +
		"\n" +
		"_1 comparison without a significant difference is not shown._\n" +
		"\n" +
		"_modified: benchmark modified, comparison not reliable._\n" +
		"\n" +
		"**Probable causes · `ParseKV-8` (allocs/op)**\n" +
		"\n" +
		"- no cause found\n" +
		"\n" +
		"**Probable causes · `ParseKV-8` (ns/op)**\n" +
		"\n" +
		"- compiler · `kv.go:42` · key escapes to heap\n" +
		"- profile · 61% in strings.genSplit (22% before)\n" +
		"- profile · third\n"
	if body != want {
		t.Errorf("body:\n%s\nwant:\n%s", body, want)
	}
	c := comment(body, "")
	if !strings.HasPrefix(c, "## benchwatch\n\n**2 regressions") || !strings.HasSuffix(c, "\n<sub>Updated for each new commit of the pull request.</sub>\n") {
		t.Errorf("comment = %q", c)
	}
}

func TestReportOnePackageNoChange(t *testing.T) {
	r := results{
		run:    store.Run{CommitSHA: strings.Repeat("a", 40), BaseSHA: new(strings.Repeat("b", 40)), GoVersion: "go1.27.4"},
		rounds: 4,
		comparisons: []store.Comparison{
			{Package: "example.com/m", Benchmark: "Sum", Unit: "ns/op", Verdict: "~"},
			{Package: "example.com/m", Benchmark: "Sum", Unit: "B/op", Verdict: "~"},
		},
	}
	title, body, n := report(r)
	if title != "No regression" || n != 0 {
		t.Errorf("title %q, %d regressions", title, n)
	}
	if !strings.Contains(body, "No significant difference.\n") || !strings.Contains(body, "_2 comparisons without") {
		t.Errorf("body:\n%s", body)
	}

	r.comparisons = []store.Comparison{{Package: "example.com/m", Benchmark: "Sum", Unit: "ns/op", BaseMedian: 1, HeadMedian: 2, Verdict: "regression"}}
	if _, body, _ := report(r); !strings.Contains(body, "| Verdict | Benchmark |") || strings.Contains(body, "Package") {
		t.Errorf("one package: body:\n%s", body)
	}
}

func TestReportManyRows(t *testing.T) {
	r := results{run: store.Run{CommitSHA: strings.Repeat("a", 40), BaseSHA: new(strings.Repeat("b", 40))}, rounds: 10}
	for range 150 {
		r.comparisons = append(r.comparisons, store.Comparison{Package: "p", Benchmark: "B", Unit: "ns/op", Verdict: "improvement"})
	}
	_, body, _ := report(r)
	if n := strings.Count(body, "| **improvement** |"); n != maxRows || !strings.Contains(body, "_50 more comparisons are not shown._") {
		t.Errorf("%d rows shown", n)
	}
}

func TestVerdictTitle(t *testing.T) {
	for _, tc := range []struct {
		r, i int
		want string
	}{
		{0, 0, "No regression"},
		{1, 0, "1 regression"},
		{0, 2, "No regression, 2 improvements"},
		{3, 1, "3 regressions, 1 improvement"},
	} {
		if got := verdictTitle(tc.r, tc.i); got != tc.want {
			t.Errorf("verdictTitle(%d, %d) = %q, want %q", tc.r, tc.i, got, tc.want)
		}
	}
}

func TestCheckRun(t *testing.T) {
	started, finished := time.Now().Add(-time.Minute), time.Now()
	base := strings.Repeat("b", 40)
	run := store.Run{ID: 12, CommitSHA: strings.Repeat("a", 40), BaseSHA: &base, StartedAt: &started, FinishedAt: &finished}
	for _, tc := range []struct {
		status, wantStatus, wantConclusion, wantTitle string
		regressions                                   int
	}{
		{"waiting", github.CheckQueued, "", "Waiting for approval", 0},
		{"queued", github.CheckQueued, "", "Queued", 0},
		{"running", github.CheckInProgress, "", "Measuring", 0},
		{"done", "", github.ConclusionSuccess, "No regression", 0},
		{"done", "", github.ConclusionFailure, "1 regression", 1},
		{"failed", "", github.ConclusionNeutral, "Could not measure", 0},
		{"cancelled", "", github.ConclusionCancelled, "Cancelled", 0},
	} {
		run.Status = tc.status
		c := checkRun(run, 10, tc.wantTitle, "report", tc.regressions)
		if c.Name != "benchwatch" || c.HeadSHA != run.CommitSHA || c.ExternalID != "12" || c.Status != tc.wantStatus ||
			c.Conclusion != tc.wantConclusion || c.Output.Title != tc.wantTitle || c.Output.Summary == "" {
			t.Errorf("%s: %+v", tc.status, c)
		}
		if (c.Conclusion != "") != (c.CompletedAt != nil) {
			t.Errorf("%s: conclusion %q with completed_at %v", tc.status, c.Conclusion, c.CompletedAt)
		}
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("short", 10); got != "short" {
		t.Errorf("truncate = %q", got)
	}
	long := strings.Repeat("é", 100) // 200 bytes
	got := truncate(long, 101)
	if len(got) > 101 || !strings.HasSuffix(got, "_The report was cut: it is too long for GitHub._\n") || !strings.HasPrefix(got, "éé") {
		t.Errorf("truncate = %q (%d bytes)", got, len(got))
	}
	if strings.ContainsRune(got, '�') {
		t.Errorf("a character was cut: %q", got)
	}
}

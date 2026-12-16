package main

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/explain"
)

func TestWriteTable(t *testing.T) {
	rows := []bench.Row{
		{Package: "example.com/kv", Name: "Sum-4", Unit: "ns/op", Base: 12, Head: 12, BaseRange: "1%", HeadRange: "1%", Delta: "~", P: 0.9, Verdict: bench.VerdictModified, Note: bench.NoteModified},
		{Package: "example.com/kv", Name: "Join-4", Unit: "ns/op", Base: 85.47, Head: 87.48, BaseRange: "8%", HeadRange: "6%", Delta: "~", P: 0.28, Verdict: bench.VerdictSame},
		{Package: "example.com/kv", Name: "Odd-4", Unit: "ns/op", BaseRange: "?", HeadRange: "?", Delta: "?", Verdict: bench.VerdictUnknown, Note: "base: stats: fewer than 4 measurements"},
		{Package: "example.com/kv", Name: "ParseKV-4", Unit: "allocs/op", Base: 3, Head: 11, BaseRange: "0%", HeadRange: "0%", Delta: "+266.67%", P: 0.000011, Verdict: bench.VerdictRegression},
		{Package: "example.com/kv", Name: "Tiny-4", Unit: "ns/op", Base: 10, Head: 10.2, BaseRange: "1%", HeadRange: "1%", Delta: "+2.00%", P: 0.01, Verdict: bench.VerdictSmall},
	}
	orig := slices.Clone(rows)
	var buf bytes.Buffer
	if err := writeTable(&buf, rows); err != nil {
		t.Fatal(err)
	}
	want := `VERDICT     PACKAGE  BENCHMARK  UNIT       BASE        HEAD        DELTA     P
regression  kv       ParseKV-4  allocs/op  3 ± 0%      11 ± 0%     +266.67%  0.000
negligible  kv       Tiny-4     ns/op      10 ± 1%     10.2 ± 1%   +2.00%    0.010
~           kv       Join-4     ns/op      85.47 ± 8%  87.48 ± 6%  ~         0.280
?           kv       Odd-4      ns/op      0 ± ?       0 ± ?       ?         -
modified    kv       Sum-4      ns/op      12 ± 1%     12 ± 1%     ~         0.900

regressions 1 · improvements 0 · negligible 1 · unchanged 1 · uncertain 1 · modified 1
`
	if buf.String() != want {
		t.Errorf("table =\n%s\nwant\n%s", buf.String(), want)
	}
	if !slices.Equal(rows, orig) {
		t.Error("writeTable modified rows")
	}
}

func TestCompareBadArgs(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{[]string{"-count", "3"}, "bw: -count must be between 4 and 20\n"},
		{[]string{"-count", "21"}, "bw: -count must be between 4 and 20\n"},
		{[]string{"a..b"}, "bw: workspace: invalid arguments: \"a..b\"\n"},
		{[]string{"a", "b", "c"}, "bw: workspace: invalid arguments: \"a b c\"\n"},
		{[]string{"-alpha", "1"}, "bw: -alpha must be strictly between 0 and 1\n"},
	}
	for _, tt := range tests {
		t.Run(strings.Join(tt.args, " "), func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(t.Context(), append([]string{"compare"}, tt.args...), &stdout, &stderr)
			if code != 2 || stderr.String() != tt.want {
				t.Errorf("code %d, stderr %q; want 2, %q", code, stderr.String(), tt.want)
			}
		})
	}
	t.Run("unknown flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), []string{"compare", "-frob"}, &stdout, &stderr); code != 2 {
			t.Errorf("code = %d, want 2", code)
		}
		if !strings.Contains(stderr.String(), "Usage: bw compare [options] [base] [head]") {
			t.Errorf("stderr = %q, want the usage", stderr.String())
		}
	})
	t.Run("-h", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), []string{"compare", "-h"}, &stdout, &stderr); code != 0 {
			t.Errorf("code = %d, want 0", code)
		}
	})
}

// demoRepo creates a Git repository holding a copy of the fixture module of
// internal/bench, with one commit, moves into it and redirects TMPDIR to a
// directory returned for inspection.
func demoRepo(t *testing.T) (repo, tmp string) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs git and go")
	}
	for _, tool := range []string{"git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " not found in PATH")
		}
	}
	for k, v := range map[string]string{
		"GIT_AUTHOR_NAME": "bw test", "GIT_AUTHOR_EMAIL": "bw@example.com",
		"GIT_COMMITTER_NAME": "bw test", "GIT_COMMITTER_EMAIL": "bw@example.com",
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
	} {
		t.Setenv(k, v)
	}
	repo = t.TempDir()
	src := filepath.Join("..", "..", "internal", "bench", "testdata", "fixture")
	if err := os.CopyFS(repo, os.DirFS(src)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "fixture"}} {
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	tmp = t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Chdir(repo)
	return repo, tmp
}

// editSum replaces the body of Sum in the working tree of the demo repository.
func editSum(t *testing.T, body string) {
	t.Helper()
	src := "package fixture\n\nvar keep []int\n\n// Sum returns the sum of xs.\nfunc Sum(xs []int) int {\n" + body + "\n}\n"
	if err := os.WriteFile("sum.go", []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

// slowerSum allocates a copy of xs on each call: allocs/op goes from 0 to 1.
const slowerSum = `	cp := make([]int, len(xs))
	copy(cp, xs)
	keep = cp
	total := 0
	for _, x := range cp {
		total += x
	}
	return total`

// sameSum is the original algorithm, written differently.
const sameSum = `	total := 0
	for i := range xs {
		total += xs[i]
	}
	return total`

func assertClean(t *testing.T, repo, tmp string) {
	t.Helper()
	entries, err := os.ReadDir(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("TMPDIR not empty: %v", entries)
	}
	cmd := exec.CommandContext(t.Context(), "git", "worktree", "list")
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(out)), "\n") + 1; n != 1 {
		t.Errorf("git worktree list has %d lines:\n%s", n, out)
	}
}

func TestCompareEndToEnd(t *testing.T) {
	repo, tmp := demoRepo(t)
	editSum(t, sameSum)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"compare", "-count", "4", "-benchtime", "100x", "-bench", "Sum"}, &stdout, &stderr)
	t.Logf("stderr:\n%s", stderr.String())
	if code != 0 && code != 1 {
		t.Fatalf("code = %d", code)
	}
	if !strings.HasPrefix(stdout.String(), "VERDICT") || !strings.Contains(stdout.String(), "Sum") {
		t.Errorf("stdout =\n%s", stdout.String())
	}
	for _, line := range []string{"bw: base HEAD (", "head . (working tree)", "bw: 1 package(s) compiled, 4 alternating rounds", "bw: round 4/4"} {
		if !strings.Contains(stderr.String(), line) {
			t.Errorf("stderr lacks %q", line)
		}
	}
	assertClean(t, repo, tmp)
}

func TestCompareJSONWhy(t *testing.T) {
	repo, tmp := demoRepo(t)
	editSum(t, slowerSum)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"compare", "-json", "-count", "4", "-benchtime", "100x", "-bench", "Sum"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("code = %d, want 1 (allocs/op regression), stderr:\n%s", code, stderr.String())
	}
	var rep report
	if err := json.Unmarshal(stdout.Bytes(), &rep, json.RejectUnknownMembers(true)); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if rep.Count != 4 || rep.Base.Spec != "HEAD" || rep.Base.Commit == "" || rep.Head.Spec != "." || len(rep.Rows) != 3 || rep.Nothing {
		t.Errorf("report = %+v", rep)
	}
	var allocs *explanation
	for i, e := range rep.Why {
		if e.Unit == "allocs/op" {
			allocs = &rep.Why[i]
		}
	}
	if allocs == nil || len(allocs.Findings) == 0 {
		t.Fatalf("why = %+v, want causes for allocs/op", rep.Why)
	}
	var sawCompiler, sawProfile bool
	for _, f := range allocs.Findings {
		switch {
		case f.Kind == explain.FindingCompiler && f.Func == "Sum" && f.File == "sum.go" && strings.Contains(f.Detail, "escapes to heap"):
			sawCompiler = true
		case f.Kind == explain.FindingProfile && f.Func == "example.com/fixture.Sum":
			sawProfile = true
		}
	}
	if !sawCompiler || !sawProfile {
		t.Errorf("findings = %+v, want the escape in Sum and its profile share", allocs.Findings)
	}
	assertClean(t, repo, tmp)
}

func TestCompareNothingToMeasure(t *testing.T) {
	repo, tmp := demoRepo(t)
	extra := "package fixture\n\n// Mul is reached by no benchmark.\nfunc Mul(a, b int) int { return a * b }\n"
	if err := os.WriteFile("mul.go", []byte(extra), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"compare", "-count", "4"}, &stdout, &stderr)
	want := textNothing + "\n" + textUncovered + "fixture.Mul\n"
	if code != 0 || stdout.String() != want {
		t.Errorf("code %d, stdout %q; want 0, %q\nstderr:\n%s", code, stdout.String(), want, stderr.String())
	}
	if strings.Contains(stderr.String(), "compiled") {
		t.Error("nothing should be compiled")
	}
	assertClean(t, repo, tmp)
}

func TestCompareModifiedBenchmark(t *testing.T) {
	repo, tmp := demoRepo(t)
	src, err := os.ReadFile("sum_test.go")
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(src), "\t\tSum(xs)", "\t\t_ = Sum(xs)", 1)
	if err := os.WriteFile("sum_test.go", []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"compare", "-count", "4", "-benchtime", "100x", "-bench", "Sum"}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "· modified 3\n") {
		t.Errorf("code %d, stdout:\n%s\nstderr:\n%s", code, stdout.String(), stderr.String())
	}
	assertClean(t, repo, tmp)
}

func TestCompareCancelled(t *testing.T) {
	repo, tmp := demoRepo(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"compare", "-count", "4"}, &stdout, &stderr)
	if code != 130 || !strings.HasSuffix(stderr.String(), "bw: interrupted\n") {
		t.Errorf("code %d, stderr %q; want 130 and bw: interrupted", code, stderr.String())
	}
	assertClean(t, repo, tmp)
}

func TestCompareNoCommon(t *testing.T) {
	repo, tmp := demoRepo(t)
	editSum(t, sameSum)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"compare", "-count", "4", "-bench", "NoSuchBenchmark"}, &stdout, &stderr)
	if code != 2 || !strings.HasSuffix(stderr.String(), "bw: no common benchmark between the two versions\n") {
		t.Errorf("code %d, stderr %q", code, stderr.String())
	}
	assertClean(t, repo, tmp)
}

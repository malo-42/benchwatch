package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/malo-42/benchwatch/internal/explain"
)

func TestProfileEndToEnd(t *testing.T) {
	repo, tmp := demoRepo(t)
	var stdout, stderr bytes.Buffer
	code := run(t.Context(), []string{"profile", "-bench", "Sum", "-benchtime", "200ms", "-top", "3"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, stderr:\n%s", code, stderr.String())
	}
	out := stdout.String()
	t.Logf("stdout:\n%s", out)
	for _, want := range []string{
		"CPU time · own share of each function\nFUNCTION",
		"\n\nallocated objects · own share of each function\nFUNCTION",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q", want)
		}
	}
	for _, want := range []string{"bw: cpu profile of Sum (base)", "bw: alloc_objects profile of Sum (head)"} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("stderr lacks %q", want)
		}
	}
	assertClean(t, repo, tmp)
}

func TestProfileBadArgs(t *testing.T) {
	tests := []struct {
		args []string
		want string
	}{
		{nil, "bw: -bench is required\n"},
		{[]string{"-bench", "X", "-top", "0"}, "bw: -top must be at least 1\n"},
		{[]string{"-bench", "X", "a..b"}, "bw: workspace: invalid arguments: \"a..b\"\n"},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), append([]string{"profile"}, tt.args...), &stdout, &stderr); code != 2 || stderr.String() != tt.want {
			t.Errorf("%v: code %d, stderr %q; want 2, %q", tt.args, code, stderr.String(), tt.want)
		}
	}
}

func TestWriteShares(t *testing.T) {
	deltas := []explain.ShareDelta{
		{Func: "example.com/kv.ParseKV", BaseFlat: 0.666, HeadFlat: 0.182},
		{Func: "strings.genSplit", BaseFlat: 0.333, HeadFlat: 0.818},
		{Func: "cut.by.top", BaseFlat: 0.1, HeadFlat: 0.2},
	}
	var buf bytes.Buffer
	if err := writeShares(&buf, "allocated objects · own share of each function", deltas, 2); err != nil {
		t.Fatal(err)
	}
	want := `allocated objects · own share of each function
FUNCTION                BASE    HEAD    DELTA
example.com/kv.ParseKV  66.6 %  18.2 %  -48.4 pts
strings.genSplit        33.3 %  81.8 %  +48.5 pts
`
	if buf.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", buf.String(), want)
	}
}

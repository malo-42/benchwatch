package main

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"strings"
	"testing"

	"github.com/malo-42/benchwatch/internal/explain"
)

func TestCompilerEndToEnd(t *testing.T) {
	repo, tmp := demoRepo(t)
	extra := "package fixture\n\n// NewInts returns a pointer to a new slice.\nfunc NewInts(n int) *[]int {\n\ts := make([]int, n)\n\treturn &s\n}\n"
	if err := os.WriteFile("new.go", []byte(extra), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"compiler"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d, stderr:\n%s", code, stderr.String())
	}
	out := stdout.String()
	t.Logf("stdout:\n%s", out)
	for _, want := range []string{"+  new.go:4  NewInts  inline  cost ", "NewInts  escape  s escapes to heap"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q", want)
		}
	}
	if !strings.HasSuffix(out, "decision(s) changed\n") || strings.Contains(out, "-  ") {
		t.Errorf("unexpected output:\n%s", out)
	}
	assertClean(t, repo, tmp)
}

func TestCompilerSameVersion(t *testing.T) {
	repo, tmp := demoRepo(t)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"compiler", "-json", "HEAD", "HEAD"}, &stdout, &stderr); code != 0 {
		t.Fatalf("code = %d, stderr:\n%s", code, stderr.String())
	}
	var rep struct {
		Changes []explain.Change `json:"changes"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &rep); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, stdout.String())
	}
	if rep.Changes == nil || len(rep.Changes) != 0 {
		t.Errorf("changes = %#v, want an empty list", rep.Changes)
	}
	assertClean(t, repo, tmp)
}

func TestWriteChanges(t *testing.T) {
	changes := []explain.Change{
		{Op: "-", Decision: explain.Decision{Kind: explain.KindInline, File: "panier.go", Line: 5, Func: "Total", Cost: 20}},
		{Op: "+", Decision: explain.Decision{Kind: explain.KindNoInline, File: "panier.go", Line: 7, Func: "Total", Cost: 92,
			Message: "function too complex: cost 92 exceeds budget 80"}},
		{Op: "+", Decision: explain.Decision{Kind: explain.KindEscape, File: "panier.go", Line: 11, Func: "Total", Message: "l.Qte escapes to heap"}},
	}
	var buf bytes.Buffer
	if err := writeChanges(&buf, changes); err != nil {
		t.Fatal(err)
	}
	want := `-  panier.go:5   Total  inline    cost 20
+  panier.go:7   Total  noinline  function too complex: cost 92 exceeds budget 80
+  panier.go:11  Total  escape    l.Qte escapes to heap

3 decision(s) changed
`
	if buf.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", buf.String(), want)
	}
	buf.Reset()
	if err := writeChanges(&buf, nil); err != nil || buf.String() != "0 decision(s) changed\n" {
		t.Errorf("no change: %q, %v", buf.String(), err)
	}
}

func TestCompilerBadArgs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"compiler", "a..b"}, &stdout, &stderr); code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if code := run(t.Context(), []string{"compiler", "-frob"}, &stdout, &stderr); code != 2 {
		t.Errorf("code = %d, want 2", code)
	}
	if code := run(t.Context(), []string{"compiler", "-h"}, &stdout, &stderr); code != 0 {
		t.Errorf("code = %d, want 0", code)
	}
}

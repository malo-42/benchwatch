package explain

import (
	"slices"
	"testing"
)

func TestProfileKey(t *testing.T) {
	for in, want := range map[string]string{
		"example.com/p.(*Soldes).Appliquer": "example.com/p.Soldes.Appliquer",
		"example.com/p.Soldes.Appliquer":    "example.com/p.Soldes.Appliquer",
		"p.Map[...]":                        "p.Map",
		"p.(*Pile[...]).Push":               "p.Pile.Push",
		"strings.genSplit":                  "strings.genSplit",
	} {
		if got := ProfileKey(in); got != want {
			t.Errorf("ProfileKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMachinery(t *testing.T) {
	for fn, want := range map[string]bool{
		"runtime.mallocgc":             true,
		"internal/bytealg.IndexByte":   true,
		"testing.(*B).Loop":            true,
		"example.com/kv.BenchmarkJoin": true,
		"strings.genSplit":             false,
		"example.com/kv.ParseKV":       false,
	} {
		if got := Machinery(fn); got != want {
			t.Errorf("Machinery(%q) = %v, want %v", fn, got, want)
		}
	}
}

func TestWeight(t *testing.T) {
	head := []Share{
		{Func: "example.com/p.Total", Cum: 0.4},
		{Func: "example.com/p.Total.func1", Cum: 0.6},
		{Func: "example.com/p.TotalTTC", Cum: 0.9},
	}
	if w := weight("example.com/p", "Total", head); w != 0.6 {
		t.Errorf("weight = %v, want 0.6 (closure included, TotalTTC excluded)", w)
	}
	if w := weight("example.com/p", "Absent", head); w != 0 {
		t.Errorf("weight = %v, want 0", w)
	}
}

func TestExplain(t *testing.T) {
	esc := func(fn, msg string) Change {
		return Change{Op: "+", Decision: Decision{Kind: KindEscape, Package: "example.com/p", File: "p.go", Line: 11, Func: fn, Message: msg}}
	}
	changes := []Change{
		esc("Total", "l.Qte escapes to heap"),
		esc("Rare", "x escapes to heap"),
		{Op: "-", Decision: Decision{Kind: KindEscape, Package: "example.com/p", Func: "Total", Message: "gone"}},
	}
	head := []Share{{Func: "example.com/p.Total", Cum: 0.72}, {Func: "example.com/p.Rare", Cum: 0.02}}
	deltas := []ShareDelta{
		{Func: "strings.genSplit", BaseCum: 0.17, HeadCum: 0.46},
		{Func: "runtime.mallocgc", BaseCum: 0.1, HeadCum: 0.5},
		{Func: "example.com/p.Small", BaseCum: 0.1, HeadCum: 0.12},
	}
	got := Explain("ns/op", changes, head, deltas)
	rise := deltas[0].HeadCum - deltas[0].BaseCum
	want := []Finding{
		{Kind: FindingCompiler, File: "p.go", Line: 11, Func: "Total", Detail: "Total: l.Qte escapes to heap", Score: 0.72},
		{Kind: FindingProfile, Func: "strings.genSplit", Detail: "46% in strings.genSplit (17% before)", Score: rise},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Explain =\n%+v\nwant\n%+v", got, want)
	}
}

func TestExplainNoInlineAndLimit(t *testing.T) {
	noinline := Change{Op: "+", Decision: Decision{Kind: KindNoInline, Package: "p", File: "p.go", Line: 7, Func: "Total",
		Message: "function too complex: cost 92 exceeds budget 80"}}
	head := []Share{{Func: "p.Total", Cum: 0.8}}
	if got := Explain("allocs/op", []Change{noinline}, head, nil); len(got) != 0 {
		t.Errorf("noinline for allocs/op: %+v", got)
	}
	got := Explain("ns/op", []Change{noinline}, head, nil)
	if len(got) != 1 || got[0].Detail != "Total is no longer inlined (function too complex: cost 92 exceeds budget 80)" {
		t.Errorf("noinline for ns/op: %+v", got)
	}

	var deltas []ShareDelta
	for i, fn := range []string{"a.F", "b.F", "c.F", "d.F", "e.F"} {
		deltas = append(deltas, ShareDelta{Func: fn, HeadCum: 0.1 * float64(i+1)})
	}
	got = Explain("B/op", nil, nil, deltas)
	if len(got) != MaxFindings || got[0].Func != "e.F" || got[2].Func != "c.F" {
		t.Errorf("five causes: %+v", got)
	}
}

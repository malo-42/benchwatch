package bench

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// series builds one Result per value for benchmark name of package pkg.
func series(pkg, name, unit string, values ...float64) []Result {
	var res []Result
	for _, v := range values {
		res = append(res, Result{Package: pkg, Name: name, Procs: 1, Iterations: 1, Metrics: map[string]float64{unit: v}})
	}
	return res
}

func TestCompareResults(t *testing.T) {
	ten := func(v float64) []float64 {
		s := make([]float64, 10)
		for i := range s {
			s[i] = v + float64(i)*0.1
		}
		return s
	}
	var base, head []Result
	add := func(name string, b, h []float64) {
		base = append(base, series("p", name, "ns/op", b...)...)
		head = append(head, series("p", name, "ns/op", h...)...)
	}
	add("Slower", ten(100), ten(120))
	add("Faster", ten(100), ten(80))
	add("Small", ten(100), ten(102))
	add("Noise", []float64{100, 102, 98, 101, 99, 100}, []float64{101, 99, 100, 98, 102, 100})
	add("ZeroBase", []float64{0, 0, 0, 0, 0}, []float64{1, 1, 1, 1, 1})
	add("ZeroHead", []float64{1, 1, 1, 1, 1}, []float64{0, 0, 0, 0, 0})
	add("Few", []float64{1, 2, 3}, []float64{1, 2, 3})
	base = append(base, series("p", "OnlyBase", "ns/op", ten(1)...)...)
	head = append(head, series("q", "OtherPackage", "ns/op", ten(1)...)...)

	rows := CompareResults(base, head, 0.05, 5)
	want := map[string]string{
		"Slower":   VerdictRegression,
		"Faster":   VerdictImprovement,
		"Small":    VerdictSmall,
		"Noise":    VerdictSame,
		"ZeroBase": VerdictRegression,
		"ZeroHead": VerdictImprovement,
		"Few":      VerdictUnknown,
	}
	var names []string
	for _, r := range rows {
		names = append(names, r.Name)
		if r.Verdict != want[r.Name] {
			t.Errorf("%s: verdict %q, want %q (%+v)", r.Name, r.Verdict, want[r.Name], r)
		}
		if r.Unit != "ns/op" || r.Package != "p" {
			t.Errorf("%s: unit %q package %q", r.Name, r.Unit, r.Package)
		}
	}
	if wantNames := []string{"Slower", "Faster", "Small", "Noise", "ZeroBase", "ZeroHead", "Few"}; !slices.Equal(names, wantNames) {
		t.Errorf("rows = %v, want %v", names, wantNames)
	}
	few := rows[len(rows)-1]
	if few.Note == "" || few.Delta != "?" || few.BaseRange != "?" || few.P != 0 || few.NBase != 3 {
		t.Errorf("Few row = %+v", few)
	}
	slower := rows[0]
	if slower.Base != 100.45 || slower.Head != 120.45 || slower.Delta != "+19.91%" || slower.NBase != 10 {
		t.Errorf("Slower row = %+v", slower)
	}
}

func TestCompareResultsOrder(t *testing.T) {
	var base, head []Result
	for _, pkg := range []string{"b", "a"} {
		r := Result{Package: pkg, Name: "X", Procs: 1, Iterations: 1,
			Metrics: map[string]float64{"allocs/op": 1, "ns/op": 2, "B/op": 3, "MB/s": 4}}
		for range 4 {
			base = append(base, r)
			head = append(head, r)
		}
	}
	var got []string
	for _, r := range CompareResults(base, head, 0.05, 5) {
		got = append(got, r.Package+" "+r.Unit)
	}
	want := []string{"b ns/op", "b B/op", "b allocs/op", "a ns/op", "a B/op", "a allocs/op"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

func TestListPackages(t *testing.T) {
	needGo(t)
	pkgs, err := ListPackages(t.Context(), fixtureDir, "./...")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"example.com/fixture"}; !slices.Equal(pkgs, want) {
		t.Errorf("ListPackages = %v, want %v", pkgs, want)
	}
}

func TestAlternate(t *testing.T) {
	bin := compileFixture(t)
	pairs := []Pair{{Base: bin, Head: bin}}
	var rounds []int
	base, head, err := Alternate(t.Context(), pairs, 3, RunOptions{Bench: "^BenchmarkSum$", BenchTime: "10x", Count: 5},
		func(r int) { rounds = append(rounds, r) })
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rounds, []int{1, 2, 3}) {
		t.Errorf("progress calls = %v", rounds)
	}
	if len(base) != 3 || len(head) != 3 {
		t.Errorf("got %d base and %d head results, want 3 each (Count forced to 1)", len(base), len(head))
	}

	// A filter that matches nothing is not an error.
	base, head, err = Alternate(t.Context(), pairs, 2, RunOptions{Bench: "^BenchmarkNothing$"}, nil)
	if err != nil || len(base)+len(head) != 0 {
		t.Errorf("no match: %d, %d, %v", len(base), len(head), err)
	}

	bad := Pair{Base: bin, Head: Binary{Path: filepath.Join(t.TempDir(), "missing"), Dir: t.TempDir()}}
	_, _, err = Alternate(t.Context(), []Pair{bad}, 2, RunOptions{Bench: "^BenchmarkSum$", BenchTime: "1x"}, nil)
	var ce *CmdError
	if !errors.As(err, &ce) || !strings.HasPrefix(err.Error(), "bench: round 1: ") {
		t.Errorf("err = %v, want a *CmdError wrapped with the round", err)
	}
}

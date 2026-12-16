package explain

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/pprof/profile"

	"github.com/malo-42/benchwatch/internal/bench"
)

func TestBenchPattern(t *testing.T) {
	for name, want := range map[string]string{
		"ParseKV":            `^BenchmarkParseKV$`,
		"Encode/format=json": `^BenchmarkEncode$/^format=json$`,
		"Size/n=1.5":         `^BenchmarkSize$/^n=1\.5$`,
	} {
		if got := BenchPattern(name); got != want {
			t.Errorf("BenchPattern(%q) = %q, want %q", name, got, want)
		}
	}
}

// fakeProfile builds a profile whose samples are stacks of function names,
// leaf first. A stack entry "B+C" is one location with two lines (B inlined
// into C).
type stack struct {
	frames []string
	value  int64
}

func writeProfile(t *testing.T, sampleType string, stacks ...stack) string {
	t.Helper()
	p := &profile.Profile{
		SampleType: []*profile.ValueType{{Type: "samples", Unit: "count"}, {Type: sampleType, Unit: "nanoseconds"}},
		PeriodType: &profile.ValueType{Type: "cpu", Unit: "nanoseconds"},
		Period:     1,
	}
	funcs := make(map[string]*profile.Function)
	fn := func(name string) *profile.Function {
		f, ok := funcs[name]
		if !ok {
			f = &profile.Function{ID: uint64(len(funcs) + 1), Name: name}
			funcs[name] = f
			p.Function = append(p.Function, f)
		}
		return f
	}
	for _, s := range stacks {
		var locs []*profile.Location
		for _, frame := range s.frames {
			loc := &profile.Location{ID: uint64(len(p.Location) + 1)}
			for _, name := range splitPlus(frame) {
				loc.Line = append(loc.Line, profile.Line{Function: fn(name)})
			}
			p.Location = append(p.Location, loc)
			locs = append(locs, loc)
		}
		p.Sample = append(p.Sample, &profile.Sample{Location: locs, Value: []int64{1, s.value}})
	}
	path := filepath.Join(t.TempDir(), "prof.pb.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Write(f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func splitPlus(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '+' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func shareMap(t *testing.T, shares []Share) map[string]Share {
	t.Helper()
	m := make(map[string]Share)
	for _, s := range shares {
		m[s.Func] = s
	}
	return m
}

func near(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestLoadProfile(t *testing.T) {
	path := writeProfile(t, SampleCPU, stack{[]string{"B", "A"}, 3}, stack{[]string{"C", "A"}, 1})
	shares, err := LoadProfile(path, SampleCPU)
	if err != nil {
		t.Fatal(err)
	}
	if shares[0].Func != "B" || shares[1].Func != "C" || shares[2].Func != "A" {
		t.Errorf("order = %v", shares)
	}
	m := shareMap(t, shares)
	if !near(m["B"].Flat, 0.75) || !near(m["C"].Flat, 0.25) || m["A"].Flat != 0 || !near(m["A"].Cum, 1) {
		t.Errorf("shares = %+v", shares)
	}
}

func TestLoadProfileRecursion(t *testing.T) {
	path := writeProfile(t, SampleCPU, stack{[]string{"B", "A", "A"}, 2})
	shares, err := LoadProfile(path, SampleCPU)
	if err != nil {
		t.Fatal(err)
	}
	if m := shareMap(t, shares); !near(m["A"].Cum, 1) {
		t.Errorf("A cum = %v, want 1", m["A"].Cum)
	}
}

func TestLoadProfileInlined(t *testing.T) {
	path := writeProfile(t, SampleCPU, stack{[]string{"Inner+Outer", "Main"}, 4})
	shares, err := LoadProfile(path, SampleCPU)
	if err != nil {
		t.Fatal(err)
	}
	m := shareMap(t, shares)
	if !near(m["Inner"].Flat, 1) || m["Outer"].Flat != 0 || !near(m["Outer"].Cum, 1) || !near(m["Main"].Cum, 1) {
		t.Errorf("shares = %+v", shares)
	}
}

func TestLoadProfileErrors(t *testing.T) {
	path := writeProfile(t, SampleCPU, stack{[]string{"A"}, 1})
	if _, err := LoadProfile(path, SampleAllocs); !errors.Is(err, ErrNoSampleType) {
		t.Errorf("err = %v, want ErrNoSampleType", err)
	}
	empty := writeProfile(t, SampleCPU, stack{[]string{"A"}, 0})
	if _, err := LoadProfile(empty, SampleCPU); !errors.Is(err, ErrEmptyProfile) {
		t.Errorf("err = %v, want ErrEmptyProfile", err)
	}
	if _, err := LoadProfile(filepath.Join(t.TempDir(), "missing"), SampleCPU); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want os.ErrNotExist", err)
	}
}

func TestDiffShares(t *testing.T) {
	base := []Share{{"a", 0.5, 0.9}, {"onlyBase", 0.3, 0.3}, {"same", 0.2, 0.2}}
	head := []Share{{"a", 0.45, 0.9}, {"onlyHead", 0.35, 0.4}, {"same", 0.2, 0.2}}
	got := DiffShares(base, head, 0.01)
	want := []ShareDelta{
		{Func: "onlyHead", HeadFlat: 0.35, HeadCum: 0.4},
		{Func: "onlyBase", BaseFlat: 0.3, BaseCum: 0.3},
		{Func: "a", BaseFlat: 0.5, HeadFlat: 0.45, BaseCum: 0.9, HeadCum: 0.9},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("got[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if n := len(DiffShares(base, head, 0.1)); n != 2 {
		t.Errorf("threshold 0.1: %d rows, want 2", n)
	}
	if !near(got[0].Delta(), 0.35) || !near(got[1].Delta(), -0.3) {
		t.Errorf("deltas = %v, %v", got[0].Delta(), got[1].Delta())
	}
}

func TestRunProfileFixture(t *testing.T) {
	needGo(t)
	dir := t.TempDir()
	bin, err := bench.Compile(t.Context(), "../bench/testdata/fixture", ".", filepath.Join(dir, "fixture.test"))
	if err != nil {
		t.Fatal(err)
	}
	for _, st := range []string{SampleCPU, SampleAllocs} {
		out := filepath.Join(dir, st+".pprof")
		if err := RunProfile(t.Context(), bin, "Sum", st, "100x", out); err != nil {
			t.Fatalf("%s: %v", st, err)
		}
		shares, err := LoadProfile(out, st)
		if errors.Is(err, ErrEmptyProfile) {
			continue // 100 fast iterations may not last one CPU sample
		}
		if err != nil {
			t.Fatalf("%s: %v", st, err)
		}
		if len(shares) == 0 {
			t.Errorf("%s: no shares", st)
		}
	}
	if err := RunProfile(t.Context(), bin, "Sum", "inuse_space", "1x", filepath.Join(dir, "x")); !errors.Is(err, ErrNoSampleType) {
		t.Errorf("err = %v, want ErrNoSampleType", err)
	}
	if err := RunProfile(t.Context(), bin, "Sum", SampleCPU, "1x", "relative.pprof"); err == nil {
		t.Error("a relative output path should be rejected")
	}
}

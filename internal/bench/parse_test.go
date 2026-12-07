package bench

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const wantUUID = 32

func TestParseLine(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		wantOK  bool
		wantErr error
		want    Result
	}{
		{"full", "BenchmarkNew-8 1000 1210 ns/op 16 B/op 1 allocs/op", true, nil,
			Result{Name: "New", Procs: 8, Iterations: 1000,
				Metrics: map[string]float64{"ns/op": 1210, "B/op": 16, "allocs/op": 1}}},
		{"no procs", "BenchmarkNew 1000 1210 ns/op", true, nil,
			Result{Name: "New", Procs: 1, Iterations: 1000, Metrics: map[string]float64{"ns/op": 1210}}},
		{"sub and decimal", "BenchmarkParse/size=10-4 50 3.5 ns/op", true, nil,
			Result{Name: "Parse/size=10", Procs: 4, Iterations: 50, Metrics: map[string]float64{"ns/op": 3.5}}},
		{"custom unit", "BenchmarkCopy-8 10 5 ns/op 487.6 MB/s 3 widgets/op", true, nil,
			Result{Name: "Copy", Procs: 8, Iterations: 10,
				Metrics: map[string]float64{"ns/op": 5, "MB/s": 487.6, "widgets/op": 3}}},
		{"name only", "BenchmarkFoo", false, nil, Result{}},
		{"lowercase", "Benchmarking is fun", false, nil, Result{}},
		{"pass", "PASS", false, nil, Result{}},
		{"empty", "", false, nil, Result{}},
		{"iter abc", "BenchmarkX-8 abc 12 ns/op", false, ErrMalformed, Result{}},
		{"iter zero", "BenchmarkX-8 0 12 ns/op", false, ErrMalformed, Result{}},
		{"iter negative", "BenchmarkX-8 -3 12 ns/op", false, ErrMalformed, Result{}},
		{"odd fields", "BenchmarkX-8 10 12 ns/op 4", false, ErrMalformed, Result{}},
		{"no pairs", "BenchmarkX-8 10", false, ErrMalformed, Result{}},
		{"dup unit", "BenchmarkX-8 10 12 ns/op 13 ns/op", false, ErrMalformed, Result{}},
		{"bad value", "BenchmarkX-8 10 x ns/op", false, ErrMalformed, Result{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok, err := ParseLine(tt.line)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if got.Name != tt.want.Name || got.Procs != tt.want.Procs ||
				got.Iterations != tt.want.Iterations || !maps.Equal(got.Metrics, tt.want.Metrics) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func open(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestParseUUID(t *testing.T) {
	res, err := Parse(open(t, "uuid.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != wantUUID {
		t.Errorf("got %d results, want %d", len(res), wantUUID)
	}
	for _, r := range res {
		if r.Package != "github.com/google/uuid" {
			t.Fatalf("Package = %q", r.Package)
		}
	}
}

func TestParseMulti(t *testing.T) {
	res, err := Parse(open(t, "multi.txt"))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"example.com/a", "example.com/b", "example.com/b"}
	if len(res) != len(want) {
		t.Fatalf("got %d results, want %d", len(res), len(want))
	}
	for i, r := range res {
		if r.Package != want[i] {
			t.Errorf("res[%d].Package = %q, want %q", i, r.Package, want[i])
		}
	}
}

func TestParseMalformed(t *testing.T) {
	_, err := Parse(open(t, "malformed.txt"))
	var le *LineError
	if !errors.As(err, &le) {
		t.Fatalf("err = %v, want *LineError", err)
	}
	if le.Line != 5 {
		t.Errorf("Line = %d, want 5", le.Line)
	}
	if !errors.Is(err, ErrMalformed) {
		t.Errorf("err = %v, want ErrMalformed", err)
	}
}

func TestParseEmpty(t *testing.T) {
	_, err := Parse(open(t, "empty.txt"))
	if !errors.Is(err, ErrNoBenchmarks) {
		t.Errorf("err = %v, want ErrNoBenchmarks", err)
	}
}

func TestParseLongLine(t *testing.T) {
	line := "BenchmarkX" + strings.Repeat("a", 200<<10) + "-8 10 5 ns/op\n"
	res, err := Parse(strings.NewReader(line))
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Errorf("got %d results, want 1", len(res))
	}
}

func FuzzParseLine(f *testing.F) {
	for _, s := range []string{
		"BenchmarkNew-8 1000 1210 ns/op 16 B/op 1 allocs/op",
		"BenchmarkParse/size=10-4 50 3.5 ns/op",
		"BenchmarkFoo", "Benchmarking is fun", "PASS", "",
		"BenchmarkX-8 abc 12 ns/op", "BenchmarkX-8 10 12 ns/op 13 ns/op",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		r, ok, err := ParseLine(line)
		if !ok || err != nil {
			return
		}
		if r.Iterations < 1 || r.Procs < 1 || len(r.Metrics) == 0 {
			t.Errorf("invalid result %+v for %q", r, line)
		}
	})
}

func BenchmarkParse(b *testing.B) {
	data, err := os.ReadFile(filepath.Join("testdata", "uuid.txt"))
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Parse(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

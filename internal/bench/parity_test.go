package bench_test

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/malo-42/benchwatch/internal/bench"
	"github.com/malo-42/benchwatch/internal/stats"
)

// TestParityBenchstat checks that bench and stats reproduce the numbers
// printed by benchstat on its own test files.
func TestParityBenchstat(t *testing.T) {
	_, oldValues := samples(t, "benchstat-old.txt")
	names, newValues := samples(t, "benchstat-new.txt")
	want := map[string]string{
		"Encode/format=json-48": "Encode/format=json-48  ± 1%  ± 1%  -17.20% (p=0.000 n=10)",
		"Encode/format=gob-48":  "Encode/format=gob-48   ± 0%  ± 2%  ~ (p=0.446 n=10)",
	}
	if len(names) != len(want) {
		t.Fatalf("got %d benchmarks, want %d", len(names), len(want))
	}
	for _, name := range names {
		c, err := stats.Compare(oldValues[name], newValues[name], 0.05)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := fmt.Sprintf("%-22s ± %s  ± %s  %s (%s)",
			name, c.Base.RangeString(), c.Head.RangeString(), c.DeltaString(), c)
		t.Log(got)
		if got != want[name] {
			t.Errorf("got  %q\nwant %q", got, want[name])
		}
	}
}

func samples(t *testing.T, file string) ([]string, map[string][]float64) {
	t.Helper()
	f, err := os.Open(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	results, err := bench.Parse(f)
	if err != nil {
		t.Fatal(err)
	}
	return bench.Samples(results, "ns/op")
}

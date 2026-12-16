package bench

import (
	"os"
	"path/filepath"
	"testing"
)

// TestRealProject compiles and runs the benchmarks of a real module, given
// by BW_REAL_MODULE (for example a clone of github.com/google/uuid).
func TestRealProject(t *testing.T) {
	dir := os.Getenv("BW_REAL_MODULE")
	if dir == "" {
		t.Skip("BW_REAL_MODULE is not set")
	}
	needGo(t)
	bin, err := Compile(t.Context(), dir, ".", filepath.Join(t.TempDir(), "real.test"))
	if err != nil {
		t.Fatal(err)
	}
	res, err := Run(t.Context(), bin, RunOptions{BenchTime: "100x"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s: %d results", bin.Package, len(res))
	if len(res) == 0 {
		t.Fatal("no results")
	}
	for _, r := range res {
		if r.Package != bin.Package {
			t.Fatalf("Package = %q, want %q", r.Package, bin.Package)
		}
	}
}

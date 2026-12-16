package bench

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestRunnerUsesExec(t *testing.T) {
	var calls []string
	fake := func(_ context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append(append([]string{dir}, env...), append([]string{name}, args...)...), " "))
		switch {
		case name == "go" && args[0] == "list" && args[2] == "{{.Dir}}":
			return []byte("/m/p\n"), nil
		case name == "go" && args[0] == "list" && args[3] == "./...":
			return []byte("example.com/p\t1\t0\nexample.com/q\t0\t0\n"), nil
		case name == "go" && args[0] == "list":
			return []byte("example.com/p\t/m/p\t1\t0\n"), nil
		case name == "go":
			return nil, nil
		}
		return []byte("pkg: example.com/p\nBenchmarkX-2 \t 100\t 50 ns/op\t 0 B/op\t 0 allocs/op\n"), nil
	}
	r := Runner{Exec: fake}
	ctx := t.Context()

	if dir, err := r.PackageDir(ctx, "/m", "example.com/p"); err != nil || dir != "/m/p" {
		t.Errorf("PackageDir = %q, %v", dir, err)
	}
	if pkgs, err := r.ListPackages(ctx, "/m", "./..."); err != nil || !slices.Equal(pkgs, []string{"example.com/p"}) {
		t.Errorf("ListPackages = %q, %v", pkgs, err)
	}
	bin, err := r.Compile(ctx, "/m", "./p", "/out/p.test")
	if err != nil || bin != (Binary{Path: "/out/p.test", Package: "example.com/p", Dir: "/m/p"}) {
		t.Fatalf("Compile = %+v, %v", bin, err)
	}
	base, head, err := r.Alternate(ctx, []Pair{{Base: bin, Head: bin}}, 2, RunOptions{Procs: 2}, nil)
	if err != nil || len(base) != 2 || len(head) != 2 || base[0].Name != "X" {
		t.Errorf("Alternate = %+v, %+v, %v", base, head, err)
	}
	last := calls[len(calls)-1]
	want := "/m/p GOMAXPROCS=2 /out/p.test -test.run=^$ -test.bench=. -test.benchmem -test.count=1 -test.cpu=2"
	if last != want {
		t.Errorf("last command = %q, want %q", last, want)
	}
}

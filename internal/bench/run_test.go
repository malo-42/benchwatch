package bench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fixtureDir = "testdata/fixture"

// needGo skips tests that run the go command in -short mode or when go is
// not installed.
func needGo(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the go command")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not found in PATH")
	}
}

// compileFixture compiles the test binary of the fixture module into a
// temporary directory.
func compileFixture(t *testing.T) Binary {
	t.Helper()
	needGo(t)
	bin, err := Compile(t.Context(), fixtureDir, ".", filepath.Join(t.TempDir(), "fixture.test"))
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestCompile(t *testing.T) {
	bin := compileFixture(t)
	t.Logf("compiled: %s (%s)", filepath.Base(bin.Path), bin.Package)
	if !filepath.IsAbs(bin.Path) || !filepath.IsAbs(bin.Dir) {
		t.Errorf("paths must be absolute: %+v", bin)
	}
	if _, err := os.Stat(bin.Path); err != nil {
		t.Errorf("binary missing: %v", err)
	}
	if bin.Package != "example.com/fixture" {
		t.Errorf("Package = %q, want example.com/fixture", bin.Package)
	}
}

func TestCompileRelativeOutput(t *testing.T) {
	needGo(t)
	fixture, err := filepath.Abs(fixtureDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	bin, err := Compile(t.Context(), fixture, ".", "fixture.test")
	if err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(wd, "fixture.test"); bin.Path != want {
		t.Errorf("Path = %q, want %q", bin.Path, want)
	}
	if _, err := os.Stat(bin.Path); err != nil {
		t.Errorf("binary missing: %v", err)
	}
}

func TestCompileNoTests(t *testing.T) {
	needGo(t)
	_, err := Compile(t.Context(), fixtureDir, "./notests", filepath.Join(t.TempDir(), "x.test"))
	if !errors.Is(err, ErrNoTests) {
		t.Fatalf("err = %v, want ErrNoTests", err)
	}
	if !strings.Contains(err.Error(), "example.com/fixture/notests") {
		t.Errorf("message %q lacks the import path", err)
	}
}

func TestCompileMissingPackage(t *testing.T) {
	needGo(t)
	_, err := Compile(t.Context(), fixtureDir, "./absent", filepath.Join(t.TempDir(), "x.test"))
	var ce *CmdError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CmdError", err)
	}
	if !strings.Contains(ce.Output, "absent") {
		t.Errorf("Output %q lacks the go error message", ce.Output)
	}
}

func TestCompileRun(t *testing.T) {
	bin := compileFixture(t)
	res, err := Run(t.Context(), bin, RunOptions{Bench: "^BenchmarkSum$", BenchTime: "100x", Count: 3, Procs: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 3 {
		t.Fatalf("got %d results, want 3", len(res))
	}
	for _, r := range res {
		t.Log(r.Package, r.FullName(), r.Iterations, r.Metrics["allocs/op"])
		if r.FullName() != "Sum-2" || r.Iterations != 100 || r.Package != "example.com/fixture" {
			t.Errorf("unexpected result %+v", r)
		}
		if _, ok := r.Metrics["allocs/op"]; !ok {
			t.Errorf("allocs/op missing in %+v", r)
		}
	}
}

func TestRunTimeout(t *testing.T) {
	bin := compileFixture(t)
	start := time.Now()
	_, err := Run(t.Context(), bin, RunOptions{Bench: "^BenchmarkHang$", Timeout: time.Second})
	elapsed := time.Since(start)
	t.Logf("stopped after %s: %v", elapsed.Round(100*time.Millisecond), err)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	if elapsed >= time.Second+KillDelay {
		t.Errorf("Run returned after %s, want less than %s", elapsed, time.Second+KillDelay)
	}
}

func TestRunCanceled(t *testing.T) {
	bin := compileFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	_, err := Run(ctx, bin, RunOptions{Bench: "^BenchmarkHang$"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestRunFail(t *testing.T) {
	bin := compileFixture(t)
	_, err := Run(t.Context(), bin, RunOptions{Bench: "^BenchmarkFail$"})
	var ce *CmdError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CmdError", err)
	}
	if !strings.Contains(ce.Output, "failed on purpose") {
		t.Errorf("Output %q lacks the failure message", ce.Output)
	}
}

func TestRunMissingBinary(t *testing.T) {
	bin := Binary{Path: filepath.Join(t.TempDir(), "missing.test"), Dir: t.TempDir()}
	_, err := Run(t.Context(), bin, RunOptions{})
	var ce *CmdError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want *CmdError", err)
	}
}

func TestCmdError(t *testing.T) {
	err := &CmdError{Args: []string{"go", "test", "-c", "-o", "/tmp/f.test", "."}, Err: errors.New("exit status 1")}
	want := `bench: "go test -c -o /tmp/f.test .": exit status 1`
	if err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
	wrapped := &CmdError{Args: []string{"x"}, Err: exec.ErrNotFound}
	if !errors.Is(wrapped, exec.ErrNotFound) {
		t.Error("errors.Is does not see the cause")
	}
}

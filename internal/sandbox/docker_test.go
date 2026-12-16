package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/malo-42/benchwatch/internal/sandbox/sandboxtest"
)

// newDocker returns a Docker for spec whose image is ready, and makes the
// test the only one that runs containers until it ends. The test is
// skipped with -short, or when Docker cannot be reached.
func newDocker(t *testing.T, spec Spec) *Docker {
	t.Helper()
	if testing.Short() {
		t.Skip("Docker test skipped with -short")
	}
	d, err := New(t.Context(), spec)
	if errors.Is(err, ErrUnavailable) {
		t.Skipf("Docker test skipped: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	sandboxtest.Lock(t)
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	if err := d.EnsureImage(ctx); err != nil {
		t.Fatal(err)
	}
	return d
}

// labelled returns the IDs of the containers that carry Label.
func labelled(t *testing.T, d *Docker) []string {
	t.Helper()
	list, err := d.cli.ContainerList(t.Context(), client.ContainerListOptions{
		All:     true,
		Filters: make(client.Filters).Add("label", Label),
	})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, c := range list.Items {
		ids = append(ids, c.ID)
	}
	return ids
}

func TestDockerExec(t *testing.T) {
	d := newDocker(t, Spec{Env: []string{"PLAT=spec", "SIDE=salad"}})

	out, err := d.Exec(t.Context(), "/tmp", []string{"PLAT=crêpe"},
		"sh", "-c", `echo "$PLAT with $SIDE"; echo $HOME; id -u; echo oops >&2; exit 3`)
	t.Log(err)
	want := "crêpe with salad\n/tmp\n" + strconv.Itoa(os.Getuid()) + "\n"
	if string(out) != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
	var exit *ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("err = %v, want an *ExitError", err)
	}
	if exit.Code != 3 || string(exit.Stderr) != "oops\n" {
		t.Errorf("ExitError = code %d, stderr %q; want code 3, stderr %q", exit.Code, exit.Stderr, "oops\n")
	}

	// Spec.User, whoever runs the test.
	other := newDocker(t, Spec{User: "12345:23456"})
	if out, err := other.Exec(t.Context(), "/tmp", nil, "sh", "-c", "id -u; id -g"); err != nil || string(out) != "12345\n23456\n" {
		t.Errorf("id with Spec.User 12345:23456 = %q, %v", out, err)
	}

	out, err = d.Exec(t.Context(), "/", nil, "echo", "fine")
	if err != nil || string(out) != "fine\n" {
		t.Errorf("echo fine = %q, %v; want %q, nil", out, err, "fine\n")
	}
}

func TestDockerIsolation(t *testing.T) {
	d := newDocker(t, Spec{Limits: Limits{Pids: 20}})
	tests := []struct {
		name string
		cmd  string
	}{
		{"no network", "wget -q -T 2 -O /dev/null http://1.1.1.1"},
		{"read-only root", "touch /etc/x"},
		{"bounded processes", "for i in $(seq 50); do sleep 5 & done; wait"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := d.Exec(t.Context(), "/tmp", nil, "sh", "-c", tt.cmd)
			t.Log(err)
			if !errors.Is(err, ErrExit) {
				t.Errorf("%s: err = %v, want ErrExit", tt.cmd, err)
			}
		})
	}

	t.Run("no capabilities", func(t *testing.T) {
		out, err := d.Exec(t.Context(), "/", nil, "grep", "CapEff", "/proc/self/status")
		if f := strings.Fields(string(out)); err != nil || len(f) != 2 || f[1] != "0000000000000000" {
			t.Errorf("grep CapEff = %q, %v; want no capability", out, err)
		}
	})
	t.Run("writable tmp", func(t *testing.T) {
		if _, err := d.Exec(t.Context(), "/tmp", nil, "touch", "/tmp/x"); err != nil {
			t.Errorf("touch /tmp/x: %v", err)
		}
	})
}

func TestDockerTimeout(t *testing.T) {
	d := newDocker(t, Spec{})
	before := labelled(t, d)

	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_, err := d.Exec(ctx, "/", nil, "sleep", "60")
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("Exec returned after %v, want less than 10s", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
	for _, id := range labelled(t, d) {
		if !slices.Contains(before, id) {
			t.Errorf("container %.12s is still there", id)
		}
	}
}

func TestDockerPrune(t *testing.T) {
	d := newDocker(t, Spec{})
	for range 2 {
		_, err := d.cli.ContainerCreate(t.Context(), client.ContainerCreateOptions{
			Config: &container.Config{
				Image:  d.spec.Image,
				Cmd:    []string{"sleep", "60"},
				Labels: map[string]string{Label: "1"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	n, err := d.Prune(t.Context())
	if err != nil || n < 2 {
		t.Errorf("Prune = %d, %v; want at least 2, nil", n, err)
	}
	if left := labelled(t, d); len(left) != 0 {
		t.Errorf("%d labelled container(s) left after Prune", len(left))
	}
}

func TestDockerBench(t *testing.T) {
	dir, cache := t.TempDir(), t.TempDir()
	if err := os.CopyFS(dir, os.DirFS("../bench/testdata/fixture")); err != nil {
		t.Fatal(err)
	}
	d := newDocker(t, Spec{
		Mounts: []string{dir, cache},
		Env:    GoEnv(cache, false),
		Limits: Limits{CPUSet: "0"},
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	bin := filepath.Join(dir, "fixture.test")
	if _, err := d.Exec(ctx, dir, nil, "go", "test", "-c", "-o", bin, "."); err != nil {
		t.Fatal(err)
	}
	out, err := d.Exec(ctx, dir, []string{"GOMAXPROCS=1"},
		bin, "-test.run=^$", "-test.bench=Sum", "-test.benchtime=100x")
	t.Log(string(out))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(strings.Split(string(out), "\n"), func(line string) bool {
		return strings.HasPrefix(line, "BenchmarkSum ")
	}) {
		t.Errorf("no BenchmarkSum line in the output")
	}
}

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/malo-42/benchwatch/internal/sandbox"
	"github.com/malo-42/benchwatch/internal/sandbox/sandboxtest"
)

func TestGiveTo(t *testing.T) {
	dir := t.TempDir()
	if err := giveTo(dir, ""); err != nil {
		t.Errorf("giveTo the worker itself = %v", err)
	}
	self := fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	if err := giveTo(dir, self); err != nil {
		t.Errorf("giveTo %s, the worker = %v", self, err)
	}
	if err := giveTo(dir, "nobody"); !errors.Is(err, sandbox.ErrBadUser) {
		t.Errorf("giveTo nobody = %v, want ErrBadUser", err)
	}
	err := giveTo(dir, "12345:23456")
	if os.Geteuid() != 0 {
		if err == nil {
			t.Error("giveTo another user without root = nil")
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if st := info.Sys().(*syscall.Stat_t); st.Uid != 12345 || st.Gid != 23456 {
		t.Errorf("owner %d:%d, want 12345:23456", st.Uid, st.Gid)
	}
}

// sandboxUser is the user of the containers in the Docker tests: another
// one when the tests run as root, like in the image of the worker.
func sandboxUser() string {
	if os.Geteuid() == 0 {
		return "65532:65532"
	}
	return ""
}

func TestCheckMounts(t *testing.T) {
	if testing.Short() {
		t.Skip("Docker test skipped with -short")
	}
	d, err := sandbox.New(t.Context(), sandbox.Spec{})
	if errors.Is(err, sandbox.ErrUnavailable) {
		t.Skipf("Docker test skipped: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	sandboxtest.Lock(t)
	spec := sandbox.Spec{Image: sandbox.DefaultImage, User: sandboxUser()}
	work, cache := t.TempDir(), t.TempDir()
	if err := giveTo(cache, spec.User); err != nil {
		t.Fatal(err)
	}
	if err := checkMounts(t.Context(), spec, work, cache); err != nil {
		t.Fatalf("checkMounts = %v", err)
	}
	if left, _ := filepath.Glob(filepath.Join(work, "*")); len(left) > 0 {
		t.Errorf("left behind: %v", left)
	}

	// A cache the containers cannot write to.
	readOnly := t.TempDir()
	if err := giveTo(readOnly, spec.User); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readOnly, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readOnly, 0o755) })
	if err := checkMounts(t.Context(), spec, work, readOnly); !errors.Is(err, errMounts) {
		t.Errorf("checkMounts with a read-only cache = %v, want errMounts", err)
	}
}

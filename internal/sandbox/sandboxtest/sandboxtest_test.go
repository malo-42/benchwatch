package sandboxtest

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLockFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")
	first, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Another open file, as in another process: it waits.
	second := make(chan *os.File, 1)
	go func() {
		f, err := lockFile(path)
		if err != nil {
			t.Error(err)
		}
		second <- f
	}()
	select {
	case f := <-second:
		_ = f.Close()
		t.Fatal("a second lock did not wait for the first one")
	case <-time.After(200 * time.Millisecond):
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-second:
		if f != nil {
			_ = f.Close()
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second lock was not granted once the first was released")
	}
}

func TestLock(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	// Cleanups run last in, first out: this one runs after those of Lock,
	// which release the lock that the goroutine below waits for.
	var done chan struct{}
	t.Cleanup(func() {
		if done != nil {
			<-done
		}
	})
	Lock(t)
	Lock(t) // again: no deadlock
	t.Run("subtest", func(t *testing.T) {
		Lock(t)
		if held != 3 {
			t.Errorf("held = %d, want 3", held)
		}
	})
	if held != 2 || file == nil {
		t.Errorf("after the subtest: held = %d, file %v; want 2 and the locked file", held, file)
	}
	// The lock is held: another open file waits for it.
	done = make(chan struct{})
	go func() {
		f, err := lockFile(filepath.Join(os.TempDir(), LockName))
		if err == nil {
			_ = f.Close()
		}
		close(done)
	}()
	select {
	case <-done:
		t.Error("the file is not locked")
	case <-time.After(200 * time.Millisecond):
	}
}

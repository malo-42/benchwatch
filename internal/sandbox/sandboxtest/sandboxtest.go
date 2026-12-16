// Package sandboxtest helps the tests that run containers of the sandbox.
package sandboxtest

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
)

// LockName is the name of the file, in the temporary directory, that Lock
// locks.
const LockName = "benchwatch-sandbox-tests.lock"

var (
	mu   sync.Mutex
	held int      // tests of this process that called Lock and have not ended
	file *os.File // the locked file, while held > 0
)

// Lock makes the tests of this process the only ones that run containers
// of the sandbox until t ends: go test runs the test processes of the
// packages in parallel, but Prune, which the worker runs at startup,
// removes every container of the sandbox on the Docker host, those of
// other tests included. Lock waits for the process that holds the lock.
// Within a process, it can be called again, by the same test or another.
func Lock(t testing.TB) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if held == 0 {
		f, err := lockFile(filepath.Join(os.TempDir(), LockName))
		if err != nil {
			t.Fatal(err)
		}
		file = f
	}
	held++
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		held--
		if held == 0 {
			_ = file.Close() // releases the lock
			file = nil
		}
	})
}

// lockFile opens the file at path and takes an exclusive flock on it,
// waiting for whoever holds it. Closing the file releases the lock.
func lockFile(path string) (*os.File, error) {
	// Read-only is enough for flock, and lets another user lock a file
	// that the first one created.
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o666)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}

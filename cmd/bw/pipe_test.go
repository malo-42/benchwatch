package main

import (
	"bytes"
	"errors"
	"syscall"
	"testing"
)

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

func TestQuietPipe(t *testing.T) {
	var buf bytes.Buffer
	if n, err := (quietPipe{&buf}).Write([]byte("abc")); n != 3 || err != nil || buf.String() != "abc" {
		t.Errorf("Write = %d, %v, %q; want 3, nil, abc", n, err, buf.String())
	}
	if n, err := (quietPipe{failingWriter{syscall.EPIPE}}).Write([]byte("abc")); n != 3 || err != nil {
		t.Errorf("closed pipe: Write = %d, %v; want 3, nil", n, err)
	}
	other := errors.New("disk full")
	if _, err := (quietPipe{failingWriter{other}}).Write([]byte("abc")); !errors.Is(err, other) {
		t.Errorf("other error: err = %v, want %v", err, other)
	}
}

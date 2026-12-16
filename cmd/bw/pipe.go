package main

import (
	"errors"
	"io"
	"syscall"
)

// quietPipe drops what is written once the reader of a pipe has gone away:
// "bw compare | head -3" ends quietly once head has what it wanted.
type quietPipe struct{ w io.Writer }

func (q quietPipe) Write(p []byte) (int, error) {
	n, err := q.w.Write(p)
	if errors.Is(err, syscall.EPIPE) {
		return len(p), nil
	}
	return n, err
}

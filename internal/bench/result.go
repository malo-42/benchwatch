package bench

import (
	"errors"
	"fmt"
)

// Result is one benchmark result line from "go test -bench" output.
type Result struct {
	Package    string
	Name       string
	Procs      int
	Iterations int64
	Metrics    map[string]float64
}

// LineError reports an error on a given line of the input.
type LineError struct {
	Line int
	Text string
	Err  error
}

// Error returns "line <n>: <cause>".
func (e *LineError) Error() string {
	return fmt.Sprintf("line %d: %v", e.Line, e.Err)
}

// Unwrap returns the cause of the error, e.Err.
func (e *LineError) Unwrap() error {
	return e.Err
}

var (
	// ErrMalformed is returned when a line looks like a result but does not
	// follow the expected format.
	ErrMalformed = errors.New("bench: malformed result line")

	// ErrNoBenchmarks is returned by Parse when the input contains no
	// benchmark result.
	ErrNoBenchmarks = errors.New("bench: no benchmark results")
)

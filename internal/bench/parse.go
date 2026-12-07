package bench

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	prefix  = "Benchmark"
	maxLine = 1 << 20
)

// ParseLine parses one line of "go test -bench" output.
// It returns ok=false for lines that are not results.
// It returns an error wrapping ErrMalformed if the line looks like a result but
// has bad iterations, a non-numeric value, an odd or zero number of value/unit
// fields, or a duplicate unit. Package is left empty.
func ParseLine(line string) (Result, bool, error) {
	rest, ok := strings.CutPrefix(line, prefix)
	if !ok {
		return Result{}, false, nil
	}
	r, _ := utf8.DecodeRuneInString(rest)
	if unicode.IsLower(r) {
		return Result{}, false, nil
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return Result{}, false, nil
	}
	name, procs := splitName(strings.TrimPrefix(fields[0], prefix))
	iter, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || iter < 1 {
		return Result{}, false, fmt.Errorf("iterations %q: %w", fields[1], ErrMalformed)
	}
	metrics, err := parseMetrics(fields[2:])
	if err != nil {
		return Result{}, false, err
	}
	return Result{Name: name, Procs: procs, Iterations: iter, Metrics: metrics}, true, nil
}

func splitName(s string) (string, int) {
	i := strings.LastIndexByte(s, '-')
	if i < 0 {
		return s, 1
	}
	n, err := strconv.Atoi(s[i+1:])
	if err != nil || n < 1 {
		return s, 1
	}
	return s[:i], n
}

func parseMetrics(f []string) (map[string]float64, error) {
	if len(f) == 0 || len(f)%2 != 0 {
		return nil, fmt.Errorf("%d metric fields: %w", len(f), ErrMalformed)
	}
	m := make(map[string]float64, len(f)/2)
	for i := 0; i < len(f); i += 2 {
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			return nil, fmt.Errorf("value %q: %w", f[i], ErrMalformed)
		}
		unit := f[i+1]
		_, dup := m[unit]
		if dup {
			return nil, fmt.Errorf("duplicate unit %q: %w", unit, ErrMalformed)
		}
		m[unit] = v
	}
	return m, nil
}

// Parse reads "go test -bench" output and returns its results in order, tagging
// each with the last "pkg:" line seen (lines up to 1 MiB).
// It stops at the first bad line and returns a *LineError, and returns
// ErrNoBenchmarks if there are no results.
func Parse(r io.Reader) ([]Result, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), maxLine)
	var (
		results []Result
		pkg     string
		n       int
	)
	for sc.Scan() {
		n++
		line := sc.Text()
		if p, ok := strings.CutPrefix(line, "pkg: "); ok {
			pkg = strings.TrimSpace(p)
			continue
		}
		res, ok, err := ParseLine(line)
		if err != nil {
			return nil, &LineError{Line: n, Text: line, Err: err}
		}
		if !ok {
			continue
		}
		res.Package = pkg
		results = append(results, res)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("bench: read: %w", err)
	}
	if len(results) == 0 {
		return nil, ErrNoBenchmarks
	}
	return results, nil
}

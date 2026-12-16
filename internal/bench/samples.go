package bench

import (
	"strconv"
	"strings"
)

// FullName returns the name as go test prints it, without "Benchmark":
// Name, followed by "-<Procs>" if Procs is not 1. For example
// "Encode/format=json-48".
func (r Result) FullName() string {
	if r.Procs == 1 {
		return r.Name
	}
	return r.Name + "-" + strconv.Itoa(r.Procs)
}

// Samples groups the values of unit by FullName. It returns the names in the
// order of their first appearance and, for each one, its values in the order
// of the results. A result without this unit is ignored. It does not look at
// Package: give it the results of a single package.
func Samples(results []Result, unit string) ([]string, map[string][]float64) {
	var names []string
	values := make(map[string][]float64)
	for _, r := range results {
		v, ok := r.Metrics[unit]
		if !ok {
			continue
		}
		name := r.FullName()
		if _, seen := values[name]; !seen {
			names = append(names, name)
		}
		values[name] = append(values[name], v)
	}
	return names, values
}

// BenchFunc returns the benchmark function of a full name, without
// "Benchmark": "ParseKV-4" gives "ParseKV", and "Encode/n=1.5-4" gives
// "Encode".
func BenchFunc(fullName string) string {
	if top, _, ok := strings.Cut(fullName, "/"); ok {
		return top
	}
	if i := strings.LastIndexByte(fullName, '-'); i > 0 && isDigits(fullName[i+1:]) {
		return fullName[:i]
	}
	return fullName
}

func isDigits(s string) bool {
	return s != "" && strings.Trim(s, "0123456789") == ""
}

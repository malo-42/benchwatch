package bench

import "strconv"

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

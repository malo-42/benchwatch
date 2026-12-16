package bench

import (
	"maps"
	"slices"
	"testing"
)

func TestFullName(t *testing.T) {
	tests := []struct {
		r    Result
		want string
	}{
		{Result{Name: "Encode/format=json", Procs: 48}, "Encode/format=json-48"},
		{Result{Name: "New", Procs: 1}, "New"},
	}
	for _, tt := range tests {
		if got := tt.r.FullName(); got != tt.want {
			t.Errorf("FullName() = %q, want %q", got, tt.want)
		}
	}
}

func TestSamples(t *testing.T) {
	results := []Result{
		{Name: "B", Procs: 8, Metrics: map[string]float64{"ns/op": 3}},
		{Name: "A", Procs: 8, Metrics: map[string]float64{"ns/op": 1, "B/op": 16}},
		{Name: "B", Procs: 8, Metrics: map[string]float64{"ns/op": 4}},
		{Name: "C", Procs: 8, Metrics: map[string]float64{"MB/s": 9}},
		{Name: "A", Procs: 4, Metrics: map[string]float64{"ns/op": 2}},
	}
	names, values := Samples(results, "ns/op")
	if want := []string{"B-8", "A-8", "A-4"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	want := map[string][]float64{"B-8": {3, 4}, "A-8": {1}, "A-4": {2}}
	if !maps.EqualFunc(values, want, slices.Equal) {
		t.Errorf("values = %v, want %v", values, want)
	}
	if names, values := Samples(results, "allocs/op"); len(names) != 0 || len(values) != 0 {
		t.Errorf("unknown unit: got %v, %v", names, values)
	}
}

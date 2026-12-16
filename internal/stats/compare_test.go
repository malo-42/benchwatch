package stats

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func repeat(v float64, n int) []float64 {
	s := make([]float64, n)
	for i := range s {
		s[i] = v
	}
	return s
}

func TestMannWhitney(t *testing.T) {
	tests := []struct {
		name string
		x, y []float64
		want float64
	}{
		{"separated", []float64{1, 2, 3, 4}, []float64{5, 6, 7, 8}, 2.0 / 70},
		{"overlap", []float64{1, 2, 3, 4, 5}, []float64{3, 4, 5, 6, 7}, 0.126984},
		{"ties only", repeat(12, 10), repeat(13, 10), 0.000011},
		{"heavy ties", append(repeat(12, 8), 13, 13), append(repeat(12, 3), repeat(13, 7)...), 0.069779},
		{"same ranks", []float64{3, 1, 2, 4}, []float64{2, 4, 1, 3}, 1},
		{"all equal", repeat(5, 4), repeat(5, 6), 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			x, y := slices.Clone(tt.x), slices.Clone(tt.y)
			p, err := MannWhitney(x, y)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(p-tt.want) > 1e-6 {
				t.Errorf("p = %.7f, want %.7f", p, tt.want)
			}
			if !slices.Equal(x, tt.x) || !slices.Equal(y, tt.y) {
				t.Error("MannWhitney modified its input")
			}
			swapped, err := MannWhitney(y, x)
			if err != nil {
				t.Fatal(err)
			}
			if math.Abs(swapped-p) > 1e-12 {
				t.Errorf("swapped p = %v, want %v", swapped, p)
			}
		})
	}
}

func TestMannWhitneyErrors(t *testing.T) {
	ok := []float64{1, 2, 3, 4}
	tests := []struct {
		name string
		x, y []float64
		want error
	}{
		{"x empty", nil, ok, ErrNoSamples},
		{"x too few", []float64{1, 2, 3}, ok, ErrTooFewSamples},
		{"y too many", ok, make([]float64, 21), ErrTooManySamples},
		{"y NaN", ok, []float64{1, 2, math.NaN(), 4}, ErrBadValue},
		{"x checked first", []float64{1}, nil, ErrTooFewSamples},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := MannWhitney(tt.x, tt.y); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestCompareErrors(t *testing.T) {
	ok := []float64{1, 2, 3, 4}
	t.Run("short head", func(t *testing.T) {
		_, err := Compare(ok, []float64{1, 2, 3}, 0.05)
		if !errors.Is(err, ErrTooFewSamples) {
			t.Fatalf("err = %v, want ErrTooFewSamples", err)
		}
		if want := "head: stats: fewer than 4 measurements"; err.Error() != want {
			t.Errorf("message = %q, want %q", err, want)
		}
	})
	t.Run("base checked first", func(t *testing.T) {
		_, err := Compare(nil, nil, 0.05)
		if want := "base: stats: empty series"; err == nil || err.Error() != want {
			t.Errorf("err = %v, want %q", err, want)
		}
	})
	for _, alpha := range []float64{0, 1, -0.1, math.NaN()} {
		if _, err := Compare(ok, ok, alpha); !errors.Is(err, ErrBadLevel) {
			t.Errorf("alpha %v: err = %v, want ErrBadLevel", alpha, err)
		}
	}
}

func TestCompare(t *testing.T) {
	c, err := Compare(repeat(12, 10), repeat(13, 10), 0.05)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Significant() || c.Base.Center != 12 || c.Head.Center != 13 {
		t.Errorf("Compare = %+v", c)
	}
	if got := c.String(); got != "p=0.000 n=10" {
		t.Errorf("String() = %q", got)
	}
	if got := c.DeltaString(); got != "+8.33%" {
		t.Errorf("DeltaString() = %q", got)
	}
}

func TestComparisonMethods(t *testing.T) {
	tests := []struct {
		name        string
		c           Comparison
		significant bool
		delta       string
		str         string
	}{
		{"P equals Alpha", Comparison{Base: Summary{Center: 100, N: 10}, Head: Summary{Center: 97, N: 10}, P: 0.05, Alpha: 0.05},
			true, "-3.00%", "p=0.050 n=10"},
		{"not significant", Comparison{Base: Summary{Center: 100, N: 10}, Head: Summary{Center: 120, N: 12}, P: 0.446, Alpha: 0.05},
			false, "~", "p=0.446 n=10+12"},
		{"equal medians", Comparison{Base: Summary{Center: 100, N: 4}, Head: Summary{Center: 100, N: 4}, P: 0.01, Alpha: 0.05},
			true, "0.00%", "p=0.010 n=4"},
		{"zero base", Comparison{Base: Summary{Center: 0, N: 4}, Head: Summary{Center: 3, N: 4}, P: 0.01, Alpha: 0.05},
			true, "?", "p=0.010 n=4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.c.Significant(); got != tt.significant {
				t.Errorf("Significant() = %v, want %v", got, tt.significant)
			}
			if got := tt.c.DeltaString(); got != tt.delta {
				t.Errorf("DeltaString() = %q, want %q", got, tt.delta)
			}
			if got := tt.c.String(); got != tt.str {
				t.Errorf("String() = %q, want %q", got, tt.str)
			}
		})
	}
	zero := Comparison{Base: Summary{Center: 0}, Head: Summary{Center: 0}}
	if got := zero.DeltaPct(); got != 0 {
		t.Errorf("DeltaPct() with two zero medians = %v, want 0", got)
	}
}

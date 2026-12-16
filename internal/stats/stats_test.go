package stats

import (
	"errors"
	"math"
	"slices"
	"testing"
)

func TestMedian(t *testing.T) {
	tests := []struct {
		name   string
		values []float64
		want   float64
	}{
		{"odd", []float64{3, 1, 2}, 2},
		{"even", []float64{4, 1, 3, 2}, 2.5},
		{"single", []float64{7}, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := slices.Clone(tt.values)
			if got := Median(in); got != tt.want {
				t.Errorf("Median(%v) = %v, want %v", tt.values, got, tt.want)
			}
			if !slices.Equal(in, tt.values) {
				t.Errorf("Median modified its input: %v, want %v", in, tt.values)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		if got := Median(nil); !math.IsNaN(got) {
			t.Errorf("Median(nil) = %v, want NaN", got)
		}
	})
}

func TestMedianCI(t *testing.T) {
	tests := []struct {
		n          int
		confidence float64
		lo, hi     int
		level      float64 // checked only when > 0
	}{
		{10, 0.95, 2, 9, 0.978515625},
		{10, 0.90, 2, 8, 0.9345703125},
		{10, 0.99, 1, 10, 0},
		{4, 0.95, 0, 5, 1},
		{5, 0.95, 0, 5, 0},
		{20, 0.95, 6, 15, 0},
		{1, 0.95, 0, 2, 1},
	}
	for _, tt := range tests {
		lo, hi, level := MedianCI(tt.n, tt.confidence)
		if lo != tt.lo || hi != tt.hi {
			t.Errorf("MedianCI(%d, %v) = %d, %d, want %d, %d", tt.n, tt.confidence, lo, hi, tt.lo, tt.hi)
		}
		if level < tt.confidence && level != 1 {
			t.Errorf("MedianCI(%d, %v) level = %v, below confidence", tt.n, tt.confidence, level)
		}
		if tt.level > 0 && math.Abs(level-tt.level) > 1e-12 {
			t.Errorf("MedianCI(%d, %v) level = %v, want %v", tt.n, tt.confidence, level, tt.level)
		}
	}
}

func TestSummarize(t *testing.T) {
	t.Run("five values", func(t *testing.T) {
		in := []float64{5, 3, 1, 4, 2}
		s, err := Summarize(in, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		if !math.IsInf(s.Lo, -1) || s.Hi != 5 || s.Center != 3 || s.N != 5 {
			t.Errorf("Summarize = %+v", s)
		}
		if !slices.Equal(in, []float64{5, 3, 1, 4, 2}) {
			t.Errorf("Summarize modified its input: %v", in)
		}
	})
	t.Run("ten values", func(t *testing.T) {
		s, err := Summarize([]float64{10, 9, 8, 7, 6, 5, 4, 3, 2, 1}, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		if s.Lo != 2 || s.Hi != 9 || s.Center != 5.5 || s.Confidence != 0.978515625 {
			t.Errorf("Summarize = %+v", s)
		}
	})
	t.Run("single value", func(t *testing.T) {
		s, err := Summarize([]float64{42}, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		if s.Center != 42 || !math.IsInf(s.Lo, -1) || !math.IsInf(s.Hi, 1) {
			t.Errorf("Summarize = %+v", s)
		}
	})

	errTests := []struct {
		name       string
		values     []float64
		confidence float64
		want       error
	}{
		{"level zero", []float64{1}, 0, ErrBadLevel},
		{"level one", []float64{1}, 1, ErrBadLevel},
		{"empty", nil, 0.95, ErrNoSamples},
		{"too many", make([]float64, 21), 0.95, ErrTooManySamples},
		{"NaN", []float64{1, math.NaN(), 3}, 0.95, ErrBadValue},
		{"Inf", []float64{1, math.Inf(1), 3}, 0.95, ErrBadValue},
		{"too many before bad value", append(make([]float64, 20), math.NaN()), 0.95, ErrTooManySamples},
	}
	for _, tt := range errTests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Summarize(tt.values, tt.confidence); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRangeString(t *testing.T) {
	inf := math.Inf(1)
	tests := []struct {
		name string
		s    Summary
		want string
	}{
		{"infinite low", Summary{Lo: -inf, Center: 1, Hi: 2}, "∞"},
		{"infinite high", Summary{Lo: 1, Center: 2, Hi: inf}, "∞"},
		{"mixed signs", Summary{Lo: -1, Center: 1, Hi: 2}, "?"},
		{"zero center", Summary{Lo: -1, Center: 0, Hi: 1}, "?"},
		{"all zero", Summary{}, "0%"},
		{"positive", Summary{Lo: 98, Center: 100, Hi: 103}, "3%"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.s.RangeString(); got != tt.want {
				t.Errorf("RangeString() = %q, want %q", got, tt.want)
			}
		})
	}
}

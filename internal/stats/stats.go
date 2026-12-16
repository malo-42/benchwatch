package stats

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

const (
	// MinCompare is the minimum number of measurements per series for a test.
	MinCompare = 4
	// MaxSamples is the maximum number of measurements per series.
	MaxSamples = 20
	// DefaultConfidence is the level of the intervals computed by Compare.
	DefaultConfidence = 0.95
)

var (
	// ErrNoSamples is returned when a series has no value.
	ErrNoSamples = errors.New("stats: empty series")
	// ErrTooFewSamples is returned when a tested series has fewer than
	// MinCompare values.
	ErrTooFewSamples = fmt.Errorf("stats: fewer than %d measurements", MinCompare)
	// ErrTooManySamples is returned when a series has more than MaxSamples
	// values.
	ErrTooManySamples = fmt.Errorf("stats: more than %d measurements", MaxSamples)
	// ErrBadValue is returned when a value is NaN, +Inf or -Inf.
	ErrBadValue = errors.New("stats: NaN or infinite value")
	// ErrBadLevel is returned when confidence or alpha is not strictly
	// between 0 and 1.
	ErrBadLevel = errors.New("stats: level out of ]0, 1[")
)

// validate checks a series in the documented order: empty, too short, too
// long, then invalid values. minLen is the minimum accepted length.
func validate(values []float64, minLen int) error {
	switch {
	case len(values) == 0:
		return ErrNoSamples
	case len(values) < minLen:
		return ErrTooFewSamples
	case len(values) > MaxSamples:
		return ErrTooManySamples
	}
	for _, v := range values {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return ErrBadValue
		}
	}
	return nil
}

func validLevel(level float64) bool {
	return level > 0 && level < 1
}

// Median returns the median of values: the middle value once sorted, or the
// mean of the two middle values if their count is even. It returns NaN if
// values is empty. It never modifies values, neither the values nor their
// order.
func Median(values []float64) float64 {
	if len(values) == 0 {
		return math.NaN()
	}
	return medianSorted(slices.Sorted(slices.Values(values)))
}

func medianSorted(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

// binomial returns P(k) = C(n, k) / 2^n, or 0 outside [0, n].
func binomial(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	return choose(n, k) / math.Pow(2, float64(n))
}

// choose returns C(n, k), exact in float64 for the sizes used here.
func choose(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	k = min(k, n-k)
	c := 1.0
	for i := 1; i <= k; i++ {
		c = c * float64(n-k+i) / float64(i)
	}
	return math.Round(c)
}

// MedianCI computes the confidence interval of the median of n sorted
// measurements x1 <= ... <= xn, as ranks: the true median lies between x_lo
// and x_hi with probability level, which is >= confidence.
//
// The method is the one used by benchstat. Let P(k) = C(n, k) / 2^n, zero
// outside [0, n]. Start with lo = m and hi = m + 1, where
// m = ceil((n + 1) / 2) - 1, and level = P(m). While level < confidence and
// P(lo - 1) or P(hi) is non-zero, add the larger of the two to level,
// preferring the left one on a tie: on the left, lo decreases by 1; on the
// right, hi increases by 1.
// lo = 0 means -Inf and hi = n + 1 means +Inf.
// Defined for 1 <= n <= MaxSamples and 0 < confidence < 1.
func MedianCI(n int, confidence float64) (lo, hi int, level float64) {
	m := (n+2)/2 - 1 // ceil((n+1)/2) - 1
	lo, hi = m, m+1
	level = binomial(n, m)
	for level < confidence {
		left, right := binomial(n, lo-1), binomial(n, hi)
		if left == 0 && right == 0 {
			break
		}
		if left >= right {
			level += left
			lo--
		} else {
			level += right
			hi++
		}
	}
	return lo, hi, level
}

// Summary describes a series of measurements by its median and the
// confidence interval of that median.
type Summary struct {
	Center     float64 // the median
	Lo, Hi     float64 // interval bounds: x_lo and x_hi, or -Inf and +Inf
	Confidence float64 // the actual level, as returned by MedianCI
	N          int     // number of measurements
}

// Summarize summarizes values by its median and the interval of MedianCI,
// converted to values. It returns ErrBadLevel if confidence is not in ]0, 1[,
// then ErrNoSamples, ErrTooManySamples or ErrBadValue depending on values.
// A single measurement is enough. It never modifies values.
func Summarize(values []float64, confidence float64) (Summary, error) {
	if !validLevel(confidence) {
		return Summary{}, ErrBadLevel
	}
	if err := validate(values, 1); err != nil {
		return Summary{}, err
	}
	sorted := slices.Sorted(slices.Values(values))
	n := len(sorted)
	lo, hi, level := MedianCI(n, confidence)
	s := Summary{
		Center:     medianSorted(sorted),
		Lo:         math.Inf(-1),
		Hi:         math.Inf(1),
		Confidence: level,
		N:          n,
	}
	if lo >= 1 {
		s.Lo = sorted[lo-1]
	}
	if hi <= n {
		s.Hi = sorted[hi-1]
	}
	return s, nil
}

func sign(x float64) int {
	switch {
	case x < 0:
		return -1
	case x > 0:
		return 1
	}
	return 0
}

// RangeString returns the width of the interval as a percentage of the
// median, like benchstat. It returns "∞" if a bound is infinite; "?" if Lo,
// Center and Hi do not all have the same sign (-, 0 or +); "0%" if Center is
// 0; otherwise max(Hi/Center - 1, 1 - Lo/Center) × 100 rounded to an integer
// with %.0f, followed by %, for example "3%".
func (s Summary) RangeString() string {
	if math.IsInf(s.Lo, 0) || math.IsInf(s.Hi, 0) {
		return "∞"
	}
	if sign(s.Lo) != sign(s.Center) || sign(s.Hi) != sign(s.Center) {
		return "?"
	}
	if s.Center == 0 {
		return "0%"
	}
	width := max(s.Hi/s.Center-1, 1-s.Lo/s.Center)
	return fmt.Sprintf("%.0f%%", width*100)
}

package stats

import (
	"errors"
	"fmt"
	"math"
	"slices"
)

const (
	MinCompare        = 4
	MaxSamples        = 20
	DefaultConfidence = 0.95
)

var (
	ErrNoSamples      = errors.New("stats: empty set")
	ErrTooFewSamples  = fmt.Errorf("stats: less than %d measures", MinCompare)
	ErrTooManySamples = fmt.Errorf("stats: more than %d measures", MaxSamples)
	ErrBadValue       = errors.New("stats: NaN or infinite value")
	ErrBadLevel       = errors.New("stats: level ouf of ]0, 1[")
)

// Median returns the median of values.
func Median(values []float64) float64 {
	n := len(values)
	if n == 0 {
		return math.NaN()
	}
	copie := slices.Clone(values)
	slices.Sort(copie)
	milieu := n / 2
	if n%2 == 0 {
		return (copie[milieu-1] + copie[milieu]) / 2.0
	}
	return copie[milieu]
}

// MedianCI computes the confidence interval of the median of n sorted
// measurements x1 <= ... <= xn, as ranks: the true median lies between x_lo and
// x_hi with probability level, whis is >= confidence.
func MedianCI(n int, confidence float64) (int, int, float64) {
	m := int(math.Ceil(float64(n+1)/2) - 1)
	lo := m
	hi := m + 1
	level := binomialProba(n, m)
	for level < confidence {
		a := binomialProba(n, lo-1)
		b := binomialProba(n, hi)
		if a <= 0 && b <= 0 {
			break
		}
		if a >= b {
			level += a
			lo--
		} else {
			level += b
			hi++
		}
	}
	return lo, hi, level
}

func binomialProba(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	a := float64(k)
	b := float64(n)
	c := 1.0
	for i := 1.0; i <= a; i++ {
		c *= (b - a + i) / i
	}
	return c / math.Pow(2, b)
}

// Summary decribes a series of measurements by its median and the confidence
// interval of that median.
type Summary struct {
	Center     float64
	Lo         float64
	Hi         float64
	Confidence float64
	N          int
}

func Summarize(values []float64, confidence float64) (Summary, error) {
	if confidence < 0 || confidence > 1 {
		return Summary{}, ErrBadLevel
	}
	center := Median(values)
	if math.IsNaN(center) {
		return Summary{}, ErrBadValue
	}
	lo, hi, level := MedianCI(len(values), confidence)
	if lo < MinCompare {
		return Summary{}, ErrNoSamples
	}
	if hi > MaxSamples {
		return Summary{}, ErrTooManySamples
	}
	return Summary{
		Center:     center,
		Lo:         lo,
		Hi:         hi,
		Confidence: level,
		N:          len(values),
	}
}

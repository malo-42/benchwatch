package stats

import (
	"fmt"
	"math"
	"slices"
)

// MannWhitney returns the exact two-sided p-value of the Mann-Whitney U test
// between x and y. Equal values receive the average rank, and the
// distribution of U takes these ties into account: every assignment of the
// N = len(x) + len(y) values to the two series is equally likely.
// With U_x and U_y the statistics of the two series:
// p = 2 × P(U <= min(U_x, U_y)), and p = 1 if U_x = U_y or if all values are
// equal. Errors: those of the table, with MinCompare as the minimum, x being
// checked before y. It modifies neither x nor y.
func MannWhitney(x, y []float64) (float64, error) {
	if err := validate(x, MinCompare); err != nil {
		return 0, err
	}
	if err := validate(y, MinCompare); err != nil {
		return 0, err
	}
	nx, ny := len(x), len(y)
	n := nx + ny

	// Merge both series, remembering where each value comes from.
	type obs struct {
		v   float64
		inX bool
	}
	all := make([]obs, 0, n)
	for _, v := range x {
		all = append(all, obs{v, true})
	}
	for _, v := range y {
		all = append(all, obs{v, false})
	}
	slices.SortFunc(all, func(a, b obs) int {
		switch {
		case a.v < b.v:
			return -1
		case a.v > b.v:
			return 1
		}
		return 0
	})

	// Groups of equal values, in sorted order. Ranks are handled doubled so
	// that average ranks (like 3.5) stay integers.
	var sizes []int
	r2x := 0 // 2 × rank sum of x
	for i := 0; i < n; {
		j := i
		for j < n && all[j].v == all[i].v {
			j++
		}
		t := j - i
		twoRank := 2*i + t + 1 // 2 × average rank of ranks i+1..j
		for k := i; k < j; k++ {
			if all[k].inX {
				r2x += twoRank
			}
		}
		sizes = append(sizes, t)
		i = j
	}
	if len(sizes) == 1 {
		return 1, nil
	}

	u2x := r2x - nx*(nx+1) // 2 × U_x
	u2y := 2*nx*ny - u2x   // 2 × U_y
	if u2x == u2y {
		return 1, nil
	}
	u2min := min(u2x, u2y)

	// counts[a][s]: number of ways to place a values of x among the groups
	// seen so far with a doubled rank sum of s.
	maxSum := n * (n + 1)
	counts := newTable(nx+1, maxSum+1)
	counts[0][0] = 1
	start := 0
	for _, t := range sizes {
		twoRank := 2*start + t + 1
		next := newTable(nx+1, maxSum+1)
		for a, row := range counts {
			for s, w := range row {
				if w == 0 {
					continue
				}
				for c := 0; c <= t && a+c <= nx; c++ {
					next[a+c][s+c*twoRank] += w * choose(t, c)
				}
			}
		}
		counts = next
		start += t
	}

	var below float64
	for s, w := range counts[nx] {
		if s-nx*(nx+1) <= u2min {
			below += w
		}
	}
	p := 2 * below / choose(n, nx)
	return math.Min(p, 1), nil
}

func newTable(rows, cols int) [][]float64 {
	t := make([][]float64, rows)
	for i := range t {
		t[i] = make([]float64, cols)
	}
	return t
}

// Comparison is the result of comparing a base series with a head series.
type Comparison struct {
	Base, Head Summary
	P          float64 // the p-value of MannWhitney
	Alpha      float64 // the significance threshold
}

// Compare summarizes base and head with DefaultConfidence and tests their
// difference with MannWhitney. It returns ErrBadLevel if alpha is not in
// ]0, 1[. Otherwise, the error of a series is wrapped with the prefix
// "base: " or "head: ", base being checked first. Example:
// "head: stats: fewer than 4 measurements".
func Compare(base, head []float64, alpha float64) (Comparison, error) {
	if !validLevel(alpha) {
		return Comparison{}, ErrBadLevel
	}
	if err := validate(base, MinCompare); err != nil {
		return Comparison{}, fmt.Errorf("base: %w", err)
	}
	if err := validate(head, MinCompare); err != nil {
		return Comparison{}, fmt.Errorf("head: %w", err)
	}
	b, err := Summarize(base, DefaultConfidence)
	if err != nil {
		return Comparison{}, fmt.Errorf("base: %w", err)
	}
	h, err := Summarize(head, DefaultConfidence)
	if err != nil {
		return Comparison{}, fmt.Errorf("head: %w", err)
	}
	p, err := MannWhitney(base, head)
	if err != nil {
		return Comparison{}, err
	}
	return Comparison{Base: b, Head: h, P: p, Alpha: alpha}, nil
}

// Significant reports whether the difference is significant: P <= Alpha.
func (c Comparison) Significant() bool {
	return c.P <= c.Alpha
}

// DeltaPct returns the difference of the medians as a percentage:
// (Head.Center / Base.Center - 1) × 100. It is 0 if both medians are equal,
// and NaN if Base.Center is 0 and Head.Center is not.
func (c Comparison) DeltaPct() float64 {
	if c.Head.Center == c.Base.Center {
		return 0
	}
	if c.Base.Center == 0 {
		return math.NaN()
	}
	return (c.Head.Center/c.Base.Center - 1) * 100
}

// DeltaString formats the difference like benchstat: "~" if the difference
// is not significant. Otherwise: "?" if DeltaPct is NaN, "0.00%" if it is 0,
// and the signed percentage with two decimals in other cases, for example
// "+17.99%" or "-3.10%".
func (c Comparison) DeltaString() string {
	if !c.Significant() {
		return "~"
	}
	d := c.DeltaPct()
	switch {
	case math.IsNaN(d):
		return "?"
	case d == 0:
		return "0.00%"
	}
	return fmt.Sprintf("%+.2f%%", d)
}

// String returns "p=0.446 n=10", or "p=0.446 n=10+12" when the two series do
// not have the same size. The p-value has three decimals.
func (c Comparison) String() string {
	if c.Base.N == c.Head.N {
		return fmt.Sprintf("p=%.3f n=%d", c.P, c.Base.N)
	}
	return fmt.Sprintf("p=%.3f n=%d+%d", c.P, c.Base.N, c.Head.N)
}

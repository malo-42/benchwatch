// Package fixture is a tiny module used to test compiling and running
// benchmarks.
package fixture

// Sum returns the sum of xs.
func Sum(xs []int) int {
	total := 0
	for _, x := range xs {
		total += x
	}
	return total
}

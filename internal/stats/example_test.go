package stats

import "fmt"

func ExampleCompare() {
	base := []float64{102, 100, 101, 99, 103, 100}
	head := []float64{111, 110, 113, 109, 112, 110}
	c, err := Compare(base, head, 0.05)
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(c.DeltaString(), c)
	// Output: +9.95% p=0.002 n=6
}

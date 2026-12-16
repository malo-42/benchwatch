// Package escape is a fixture whose compiler decisions are known.
package escape

// Point is a small struct.
type Point struct{ X, Y int }

// Copie returns a Point by value: nothing escapes.
func Copie(x, y int) Point {
	return Point{x, y}
}

// Adresse returns a pointer: the Point escapes to the heap.
func Adresse(x, y int) *Point {
	return &Point{x, y}
}

// Norme returns the Manhattan norm of p.
func (p *Point) Norme() int {
	return abs(p.X) + abs(p.Y)
}

var kept *Point

// Garder stores p in a global variable: p leaks.
func Garder(p *Point) {
	kept = p
}

// Bloquee is never inlined.
//
//go:noinline
func Bloquee(x int) int {
	return x * 2
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

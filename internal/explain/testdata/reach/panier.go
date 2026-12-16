// Package panier is a fixture for the static call graph.
package panier

import "strings"

// Ligne is one line of a basket.
type Ligne struct{ Prix, Qte int }

// Soldes applies a discount.
type Soldes struct{ Pct int }

// Appliquer applies the discount to a total.
func (s *Soldes) Appliquer(total int) int {
	return total - total*s.Pct/100
}

// Total returns the discounted total.
func Total(ls []Ligne, s *Soldes) int {
	sum := 0
	add := func(l Ligne) { sum += l.Prix * l.Qte }
	for _, l := range ls {
		add(l)
	}
	return s.Appliquer(sum)
}

// Pile is a generic stack.
type Pile[T any] struct{ items []T }

// Push adds v on top.
func (p *Pile[T]) Push(v T) { p.items = append(p.items, v) }

// Noms returns the names in upper case.
func Noms(ns []string) []string {
	var p Pile[string]
	for _, n := range ns {
		p.Push(strings.ToUpper(n))
	}
	return p.items
}

// Export is not called by any benchmark.
func Export(ls []Ligne) string {
	return "CSV"
}

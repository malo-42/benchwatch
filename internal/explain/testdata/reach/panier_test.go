package panier

import "testing"

func BenchmarkTotal(b *testing.B) {
	ls := []Ligne{{1, 2}, {3, 4}}
	s := &Soldes{Pct: 10}
	for b.Loop() {
		Total(ls, s)
	}
}

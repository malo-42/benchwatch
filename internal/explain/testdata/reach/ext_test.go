package panier_test

import (
	"testing"

	panier "example.com/reach"
)

func BenchmarkNoms(b *testing.B) {
	for b.Loop() {
		panier.Noms([]string{"a", "b"})
	}
}

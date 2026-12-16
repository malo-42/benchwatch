package fixture

import (
	"os"
	"testing"
	"time"
)

func BenchmarkSum(b *testing.B) {
	if _, err := os.Stat("testdata/in.txt"); err != nil {
		b.Fatal(err)
	}
	xs := make([]int, 1000)
	for i := range xs {
		xs[i] = i
	}
	for b.Loop() {
		Sum(xs)
	}
}

func BenchmarkHang(b *testing.B) {
	time.Sleep(time.Hour)
}

func BenchmarkFail(b *testing.B) {
	b.Fatal("failed on purpose")
}

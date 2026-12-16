package explain

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFuncsFixture(t *testing.T) {
	spans, err := Funcs(filepath.Join("testdata", "escape", "esc.go"))
	if err != nil {
		t.Fatal(err)
	}
	want := []FuncSpan{
		{"Copie", 8, 10},
		{"Adresse", 13, 15},
		{"Point.Norme", 18, 20},
		{"Garder", 25, 27},
		{"Bloquee", 32, 34},
		{"abs", 36, 41},
	}
	if !slices.Equal(spans, want) {
		t.Errorf("Funcs =\n%v\nwant\n%v", spans, want)
	}
}

func TestFuncsClosureAndGenerics(t *testing.T) {
	src := `package pile

type Pile[T any] struct{ items []T }

func (s *Pile[T]) Push(v T) {
	s.items = append(s.items, v)
}

type Paire[K comparable, V any] struct{}

func (Paire[K, V]) Vide() bool { return true }

func Compteur() func() int {
	n := 0
	return func() int {
		n++
		return n
	}
}
`
	path := filepath.Join(t.TempDir(), "pile.go")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	spans, err := Funcs(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []FuncSpan{{"Pile.Push", 5, 7}, {"Paire.Vide", 11, 11}, {"Compteur", 13, 19}}
	if !slices.Equal(spans, want) {
		t.Errorf("Funcs = %v, want %v", spans, want)
	}
	if got := funcAt(spans, 16); got != "Compteur" {
		t.Errorf("closure line belongs to %q, want Compteur", got)
	}
	if got := funcAt(spans, 9); got != "" {
		t.Errorf("type line belongs to %q, want none", got)
	}
}

func TestFuncsSyntaxError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.go")
	if err := os.WriteFile(path, []byte("package x\nfunc {"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Funcs(path); err == nil {
		t.Error("want a syntax error")
	}
}

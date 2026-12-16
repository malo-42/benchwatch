package explain

import (
	"errors"
	"slices"
	"testing"
)

func TestReach(t *testing.T) {
	needGo(t)
	reach, err := Reach(t.Context(), "testdata/reach", "example.com/reach")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"Total": {"Soldes.Appliquer", "Total"},
		"Noms":  {"Noms", "Pile.Push"},
	}
	if len(reach) != len(want) {
		t.Fatalf("Reach = %v, want %v", reach, want)
	}
	for name, funcs := range want {
		if !slices.Equal(reach[name], funcs) {
			t.Errorf("Reach[%s] = %v, want %v", name, reach[name], funcs)
		}
	}
	for _, funcs := range reach {
		if slices.Contains(funcs, "Export") {
			t.Error("Export is reached by no benchmark")
		}
	}
}

func TestReachLoadError(t *testing.T) {
	needGo(t)
	if _, err := Reach(t.Context(), "testdata/reach", "example.com/reach/absent"); !errors.Is(err, ErrLoad) {
		t.Errorf("err = %v, want ErrLoad", err)
	}
}

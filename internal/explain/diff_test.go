package explain

import (
	"slices"
	"strings"
	"testing"
)

func TestDiffByStrings(t *testing.T) {
	id := func(s string) string { return s }
	tests := []struct {
		name           string
		base, head     []string
		added, removed []string
	}{
		{"empty", nil, nil, nil, nil},
		{"same", []string{"a", "b"}, []string{"b", "a"}, nil, nil},
		{"added", []string{"a"}, []string{"a", "b"}, []string{"b"}, nil},
		{"removed", []string{"a", "b"}, []string{"b"}, nil, []string{"a"}},
		{"repeated", []string{"x", "x"}, []string{"x", "y", "x", "x"}, []string{"y", "x"}, nil},
		{"both sides", []string{"a", "c", "a"}, []string{"b", "a", "d"}, []string{"b", "d"}, []string{"c", "a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			added, removed := DiffBy(tt.base, tt.head, id)
			if !slices.Equal(added, tt.added) || !slices.Equal(removed, tt.removed) {
				t.Errorf("DiffBy = %v, %v; want %v, %v", added, removed, tt.added, tt.removed)
			}
		})
	}
	if a, r := DiffBy([]string{}, []string{}, id); a != nil || r != nil {
		t.Errorf("empty lists: %#v, %#v; want nil, nil", a, r)
	}
}

func TestDiffByStructs(t *testing.T) {
	type item struct {
		Name string
		N    int
	}
	base := []item{{"a", 1}, {"b", 2}, {"b", 3}}
	head := []item{{"B", 4}, {"c", 5}, {"b", 6}}
	key := func(i item) string { return strings.ToLower(i.Name) }
	added, removed := DiffBy(base, head, key)
	// Keys: base a, b, b; head b, c, b → added c; removed a.
	if !slices.Equal(added, []item{{"c", 5}}) || !slices.Equal(removed, []item{{"a", 1}}) {
		t.Errorf("DiffBy = %v, %v", added, removed)
	}
}

func TestDiffDecisions(t *testing.T) {
	base := []Decision{
		{Kind: KindInline, File: "kv.go", Line: 5, Func: "Total", Cost: 20},
		{Kind: KindEscape, File: "kv.go", Line: 9, Func: "Moved", Message: "x escapes to heap"},
		{Kind: KindInline, File: "a.go", Line: 3, Func: "Small", Cost: 4},
	}
	head := []Decision{
		{Kind: KindInline, File: "a.go", Line: 3, Func: "Small", Cost: 9},                        // cost changed
		{Kind: KindEscape, File: "kv.go", Line: 30, Func: "Moved", Message: "x escapes to heap"}, // moved
		{Kind: KindNoInline, File: "kv.go", Line: 7, Func: "Total", Cost: 92, Message: "function too complex: cost 92 exceeds budget 80"},
	}
	got := DiffDecisions(base, head)
	if len(got) != 2 {
		t.Fatalf("got %d changes, want 2: %+v", len(got), got)
	}
	if got[0].Op != "-" || got[0].Decision.Kind != KindInline || got[0].Decision.Func != "Total" {
		t.Errorf("first change = %+v", got[0])
	}
	if got[1].Op != "+" || got[1].Decision.Kind != KindNoInline {
		t.Errorf("second change = %+v", got[1])
	}
	if changes := DiffDecisions(base, base); len(changes) != 0 {
		t.Errorf("no difference: %v", changes)
	}
}

func TestDiffDecisionsOrder(t *testing.T) {
	d := func(file, fn, msg string) Decision {
		return Decision{Kind: KindEscape, File: file, Func: fn, Message: msg}
	}
	base := []Decision{d("b.go", "F", "x"), d("a.go", "G", "y")}
	head := []Decision{d("b.go", "F", "z"), d("a.go", "A", "w")}
	var got []string
	for _, c := range DiffDecisions(base, head) {
		got = append(got, c.Op+c.Decision.File+":"+c.Decision.Func)
	}
	want := []string{"+a.go:A", "-a.go:G", "-b.go:F", "+b.go:F"}
	if !slices.Equal(got, want) {
		t.Errorf("order = %v, want %v", got, want)
	}
}

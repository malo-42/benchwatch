package explain

import (
	"cmp"
	"slices"
)

// DiffBy compares base and head by key. added holds the elements of head
// whose key is more frequent in head than in base: the last ones of each
// key, in head order. removed is the symmetric, in base order. Elements
// whose key is as frequent on both sides do not appear. Two empty lists
// give nil, nil.
func DiffBy[T any, K comparable](base, head []T, key func(T) K) (added, removed []T) {
	return surplus(head, base, key), surplus(base, head, key)
}

// surplus returns the elements of xs whose key appears more often in xs
// than in ys: the last ones of each key, in xs order.
func surplus[T any, K comparable](xs, ys []T, key func(T) K) []T {
	count := make(map[K]int, len(ys))
	for _, y := range ys {
		count[key(y)]++
	}
	// The first occurrences in xs are matched by ys; the rest is surplus.
	var out []T
	for _, x := range xs {
		k := key(x)
		if count[k] > 0 {
			count[k]--
			continue
		}
		out = append(out, x)
	}
	return out
}

// Change is a decision removed ("-") or added ("+") between two versions.
type Change struct {
	Op       string   `json:"op"` // "-" or "+"
	Decision Decision `json:"decision"`
}

// decisionKey identifies a decision across versions: lines and costs move
// with every edit, so they are not part of it.
type decisionKey struct {
	Kind, File, Func, Message string
}

func keyOf(d Decision) decisionKey {
	k := decisionKey{Kind: d.Kind, File: d.File, Func: d.Func}
	if d.Kind == KindEscape || d.Kind == KindLeak {
		k.Message = d.Message
	}
	return k
}

// DiffDecisions returns the decisions removed (Op "-") and added (Op "+")
// between base and head, with DiffBy. The key is Kind, File and Func, plus
// Message for escape and leak. Stable sort by File, then Func, then "-"
// before "+". No difference: an empty or nil slice.
func DiffDecisions(base, head []Decision) []Change {
	added, removed := DiffBy(base, head, keyOf)
	changes := make([]Change, 0, len(added)+len(removed))
	for _, d := range removed {
		changes = append(changes, Change{Op: "-", Decision: d})
	}
	for _, d := range added {
		changes = append(changes, Change{Op: "+", Decision: d})
	}
	slices.SortStableFunc(changes, func(a, b Change) int {
		return cmp.Or(
			cmp.Compare(a.Decision.File, b.Decision.File),
			cmp.Compare(a.Decision.Func, b.Decision.Func),
			cmp.Compare(opRank(a.Op), opRank(b.Op)),
		)
	})
	return changes
}

func opRank(op string) int {
	if op == "-" {
		return 0
	}
	return 1
}

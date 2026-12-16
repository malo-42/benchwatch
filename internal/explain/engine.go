package explain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// Kinds of findings.
const (
	FindingCompiler = "compiler" // a cause found in the compiler decisions
	FindingProfile  = "profile"  // a cause found in the profiles
)

const (
	// MinShare is the minimum weight of a function, and the minimum rise of
	// a cumulative share, for a finding.
	MinShare = 0.05
	// MaxFindings is the maximum number of findings per row.
	MaxFindings = 3
)

// Finding is a probable cause of a regression.
type Finding struct {
	Kind   string  `json:"kind"`          // FindingCompiler or FindingProfile
	File   string  `json:"file,omitzero"` // file of the decision; empty for a profile
	Line   int     `json:"line,omitzero"` // line of the decision; 0 for a profile
	Func   string  `json:"func"`          // the function: Total, or strings.genSplit
	Detail string  `json:"detail"`        // the sentence shown to the user
	Score  float64 `json:"score"`         // estimated impact, between 0 and 1, for ranking
}

// ProfileKey removes "(*" and ")" from a profile name, then everything from
// the first "[" to the last "]": "example.com/p.(*Soldes).Appliquer" gives
// "example.com/p.Soldes.Appliquer", and "p.Map[...]" gives "p.Map".
func ProfileKey(name string) string {
	name = strings.ReplaceAll(name, "(*", "")
	name = strings.ReplaceAll(name, ")", "")
	if i, j := strings.IndexByte(name, '['), strings.LastIndexByte(name, ']'); i >= 0 && j > i {
		name = name[:i] + name[j+1:]
	}
	return name
}

// Machinery reports whether fn is machinery: a name that starts with
// "runtime.", "internal/" or "testing.", or whose part after the last dot
// starts with "Benchmark".
func Machinery(fn string) bool {
	for _, prefix := range []string{"runtime.", "internal/", "testing."} {
		if strings.HasPrefix(fn, prefix) {
			return true
		}
	}
	last := fn[strings.LastIndexByte(fn, '.')+1:]
	return strings.HasPrefix(last, "Benchmark")
}

// weight returns the largest Cum of the head shares whose ProfileKey is
// pkg.fn, or starts with pkg.fn.func (its closures). 0 if absent.
func weight(pkg, fn string, head []Share) float64 {
	full := pkg + "." + fn
	var w float64
	for _, s := range head {
		key := ProfileKey(s.Func)
		if key == full || strings.HasPrefix(key, full+".func") {
			w = max(w, s.Cum)
		}
	}
	return w
}

// Explain returns the probable causes of a regression of the unit unit:
//
//   - compiler: an added ("+") escape decision (any unit) or noinline
//     decision (ns/op only) whose function weighs at least MinShare in head;
//     the score is that weight;
//   - profile: a ShareDelta whose HeadCum - BaseCum >= MinShare and that is
//     not Machinery; the score is that rise.
//
// changes comes from DiffDecisions, head and deltas from the profile that
// matches the unit (cpu for ns/op, alloc_objects otherwise). Stable sort by
// Score descending, then Kind, then Func; at most MaxFindings causes.
func Explain(unit string, changes []Change, head []Share, deltas []ShareDelta) []Finding {
	var findings []Finding
	for _, c := range changes {
		d := c.Decision
		if c.Op != "+" {
			continue
		}
		var detail string
		switch {
		case d.Kind == KindEscape:
			detail = fmt.Sprintf("%s: %s", d.Func, d.Message)
		case d.Kind == KindNoInline && unit == "ns/op":
			detail = fmt.Sprintf("%s is no longer inlined (%s)", d.Func, d.Message)
		default:
			continue
		}
		w := weight(d.Package, d.Func, head)
		if w < MinShare {
			continue
		}
		findings = append(findings, Finding{
			Kind: FindingCompiler, File: d.File, Line: d.Line, Func: d.Func, Detail: detail, Score: w,
		})
	}
	for _, d := range deltas {
		rise := d.HeadCum - d.BaseCum
		if rise < MinShare || Machinery(d.Func) {
			continue
		}
		findings = append(findings, Finding{
			Kind:   FindingProfile,
			Func:   d.Func,
			Detail: fmt.Sprintf("%.0f%% in %s (%.0f%% before)", d.HeadCum*100, d.Func, d.BaseCum*100),
			Score:  rise,
		})
	}
	slices.SortStableFunc(findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Func, b.Func))
	})
	return findings[:min(len(findings), MaxFindings)]
}

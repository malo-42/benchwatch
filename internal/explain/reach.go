package explain

import (
	"context"
	"errors"
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strings"

	"golang.org/x/tools/go/callgraph"
	"golang.org/x/tools/go/callgraph/cha"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/ssa"
	"golang.org/x/tools/go/ssa/ssautil"
)

// ErrLoad is returned when packages.Load fails or the package has errors.
// It is wrapped.
var ErrLoad = errors.New("explain: cannot load the package")

// FuncName returns the original name of fn, in the format of FuncSpan.Name:
// "Total", "Soldes.Appliquer". A closure of Total gives "Total", an
// instance of a generic function the name of the generic function.
func FuncName(fn *ssa.Function) string {
	for {
		if p := fn.Parent(); p != nil {
			fn = p
			continue
		}
		if o := fn.Origin(); o != nil && o != fn {
			fn = o
			continue
		}
		break
	}
	name := fn.Name()
	// Synthetic wrappers are named like "Norme$bound" or "Norme$thunk".
	if i := strings.IndexByte(name, '$'); i >= 0 {
		name = name[:i]
	}
	if recv := fn.Signature.Recv(); recv != nil {
		if t := recvTypeName(recv.Type()); t != "" {
			return t + "." + name
		}
	}
	return name
}

// recvTypeName returns the name of a receiver type, without pointer or type
// arguments.
func recvTypeName(t types.Type) string {
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem()
	}
	switch n := types.Unalias(t).(type) {
	case *types.Named:
		return n.Origin().Obj().Name()
	case *types.TypeParam:
		return n.Obj().Name()
	}
	return ""
}

// Reach loads pkg (an import path) from moduleDir with its tests
// (packages.LoadSyntax, Tests: true), builds the CHA call graph, then, for
// each Benchmark… function defined in a _test.go file of pkg or pkg_test,
// walks the graph breadth-first without expanding functions outside these
// two packages. Key: the name without "Benchmark". Value: the FuncName
// reached in pkg, Benchmark… excluded, sorted, without duplicates.
// Load errors: ErrLoad wrapped.
func Reach(ctx context.Context, moduleDir, pkg string) (map[string][]string, error) {
	cfg := &packages.Config{
		Context: ctx,
		Dir:     moduleDir,
		Mode:    packages.LoadSyntax,
		Tests:   true,
	}
	pkgs, err := packages.Load(cfg, pkg)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLoad, err)
	}
	if err := firstError(pkgs); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrLoad, err)
	}

	prog, ssaPkgs := ssautil.Packages(pkgs, ssa.InstantiateGenerics)
	prog.Build()
	cg := cha.CallGraph(prog)

	inScope := func(fn *ssa.Function) bool {
		p := pkgPath(fn)
		return p == pkg || p == pkg+"_test"
	}

	reach := make(map[string][]string)
	for _, sp := range ssaPkgs {
		if sp == nil || (sp.Pkg.Path() != pkg && sp.Pkg.Path() != pkg+"_test") {
			continue
		}
		for _, m := range sp.Members {
			fn, ok := m.(*ssa.Function)
			if !ok || !strings.HasPrefix(fn.Name(), "Benchmark") ||
				!strings.HasSuffix(prog.Fset.Position(fn.Pos()).Filename, "_test.go") {
				continue
			}
			reach[strings.TrimPrefix(fn.Name(), "Benchmark")] = walk(cg.Nodes[fn], pkg, inScope)
		}
	}
	return reach, nil
}

// walk returns the names of the functions of pkg reachable from start,
// breadth-first, without expanding functions outside the scope.
func walk(start *callgraph.Node, pkg string, inScope func(*ssa.Function) bool) []string {
	if start == nil {
		return nil
	}
	seen := map[*callgraph.Node]bool{start: true}
	queue := []*callgraph.Node{start}
	names := make(map[string]bool)
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, e := range n.Out {
			next := e.Callee
			if seen[next] {
				continue
			}
			seen[next] = true
			fn := next.Func
			if !inScope(fn) {
				continue // a dependency, the standard library, testing…
			}
			if pkgPath(fn) == pkg {
				if name := FuncName(fn); !strings.HasPrefix(name, "Benchmark") {
					names[name] = true
				}
			}
			queue = append(queue, next)
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// pkgPath returns the import path of the package that defines fn, looking
// through closures and generic instances.
func pkgPath(fn *ssa.Function) string {
	for fn != nil {
		if fn.Pkg != nil {
			return fn.Pkg.Pkg.Path()
		}
		switch {
		case fn.Parent() != nil:
			fn = fn.Parent()
		case fn.Origin() != nil && fn.Origin() != fn:
			fn = fn.Origin()
		default:
			if obj, ok := fn.Object().(*types.Func); ok && obj.Pkg() != nil {
				return obj.Pkg().Path()
			}
			return ""
		}
	}
	return ""
}

// firstError returns the first error of pkgs or of their dependencies.
func firstError(pkgs []*packages.Package) error {
	var first error
	packages.Visit(pkgs, nil, func(p *packages.Package) {
		if first == nil && len(p.Errors) > 0 {
			first = p.Errors[0]
		}
	})
	return first
}

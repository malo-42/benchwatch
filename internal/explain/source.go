package explain

import (
	"bytes"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// FuncSource is a top-level declaration and its text.
type FuncSource struct {
	Name string `json:"name"` // function name; for a type, var or const block: "decl:" and the first declared name
	Src  string `json:"src"`  // exact text of the declaration, from Pos() to End()
}

// PackageSources reads the .go files of dir (without going into
// subdirectories): the _test.go files if tests is true, the others
// otherwise. It returns one FuncSource per top-level declaration, imports
// excepted, in the order of the files then of the declarations.
func PackageSources(dir string, tests bool) ([]FuncSource, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var sources []FuncSource
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || filepath.Ext(name) != ".go" || strings.HasSuffix(name, "_test.go") != tests {
			continue
		}
		found, err := fileSources(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		sources = append(sources, found...)
	}
	return sources, nil
}

func fileSources(path string) ([]FuncSource, error) {
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	text := func(n ast.Node) string {
		return string(src[fset.Position(n.Pos()).Offset:fset.Position(n.End()).Offset])
	}
	var sources []FuncSource
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) > 0 {
				name = receiverName(d.Recv.List[0].Type) + "." + name
			}
			sources = append(sources, FuncSource{Name: name, Src: text(d)})
		case *ast.GenDecl:
			if d.Tok == token.IMPORT || len(d.Specs) == 0 {
				continue
			}
			sources = append(sources, FuncSource{Name: "decl:" + firstName(d.Specs[0]), Src: text(d)})
		}
	}
	return sources, nil
}

func firstName(spec ast.Spec) string {
	switch s := spec.(type) {
	case *ast.TypeSpec:
		return s.Name.Name
	case *ast.ValueSpec:
		if len(s.Names) > 0 {
			return s.Names[0].Name
		}
	}
	return ""
}

// ChangedFuncs returns, sorted and without duplicates, the names of the
// FuncSources of head that are not identical (same Name and same Src) in
// base: new or modified declarations. It relies on DiffBy.
func ChangedFuncs(base, head []FuncSource) []string {
	added, _ := DiffBy(base, head, func(f FuncSource) FuncSource { return f })
	var names []string
	for _, f := range added {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// SameTree reports whether directories a and b contain, recursively, the
// same regular files (relative paths) with the same content. A missing
// directory counts as an empty one.
func SameTree(a, b string) (bool, error) {
	return sameFiles(a, b, func(string, bool) bool { return true })
}

// SameOutside compares like SameTree the modules a and b, but only go.mod,
// go.sum and the .go files that do not end with _test.go, ignoring testdata
// directories and those whose name starts with "." or "_". Files placed
// directly in a directory of skip (paths relative to the module, separated
// by "/", "." for the root) are ignored.
func SameOutside(a, b string, skip []string) (bool, error) {
	keep := func(rel string, dir bool) bool {
		name := relBase(rel)
		if dir {
			ignored := name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")
			return rel == "." || !ignored
		}
		if slices.Contains(skip, relDir(rel)) {
			return false
		}
		return name == "go.mod" || name == "go.sum" ||
			(strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go"))
	}
	return sameFiles(a, b, keep)
}

// relBase and relDir work on slash-separated relative paths.
func relBase(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[i+1:]
	}
	return rel
}

func relDir(rel string) string {
	if i := strings.LastIndexByte(rel, '/'); i >= 0 {
		return rel[:i]
	}
	return "."
}

func sameFiles(a, b string, keep func(rel string, dir bool) bool) (bool, error) {
	fa, err := readTree(a, keep)
	if err != nil {
		return false, err
	}
	fb, err := readTree(b, keep)
	if err != nil {
		return false, err
	}
	return maps.EqualFunc(fa, fb, bytes.Equal), nil
}

// readTree returns the content of the regular files under root kept by
// keep, by slash-separated relative path. A missing root gives an empty map.
func readTree(root string, keep func(rel string, dir bool) bool) (map[string][]byte, error) {
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == root && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipDir
			}
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if !keep(rel, true) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !keep(rel, false) {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		files[rel] = data
		return nil
	})
	return files, err
}

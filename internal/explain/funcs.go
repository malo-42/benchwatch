package explain

import (
	"go/ast"
	"go/parser"
	"go/token"
)

// FuncSpan is a function and its lines.
type FuncSpan struct {
	Name  string `json:"name"`  // Total; for a method, Point.Norme (receiver type without * or type parameters)
	Start int    `json:"start"` // line of the func keyword
	End   int    `json:"end"`   // line of the closing brace
}

// Funcs reads the Go file path and returns its top-level function and
// method declarations, in file order. Closures are part of the function
// that contains them. A syntax error is returned as is.
func Funcs(path string) ([]FuncSpan, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var spans []FuncSpan
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := fd.Name.Name
		if fd.Recv != nil && len(fd.Recv.List) > 0 {
			name = receiverName(fd.Recv.List[0].Type) + "." + name
		}
		spans = append(spans, FuncSpan{
			Name:  name,
			Start: fset.Position(fd.Pos()).Line,
			End:   fset.Position(fd.End()).Line,
		})
	}
	return spans, nil
}

// receiverName returns the name of a receiver type, without pointer or
// type parameters: *Pile[T] gives Pile.
func receiverName(expr ast.Expr) string {
	for {
		switch e := expr.(type) {
		case *ast.StarExpr:
			expr = e.X
		case *ast.ParenExpr:
			expr = e.X
		case *ast.IndexExpr:
			expr = e.X
		case *ast.IndexListExpr:
			expr = e.X
		case *ast.Ident:
			return e.Name
		default:
			return ""
		}
	}
}

// funcAt returns the name of the span containing line, or "".
func funcAt(spans []FuncSpan, line int) string {
	for _, s := range spans {
		if s.Start <= line && line <= s.End {
			return s.Name
		}
	}
	return ""
}

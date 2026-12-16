package explain

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageSourcesAndChangedFuncs(t *testing.T) {
	base, head := t.TempDir(), t.TempDir()
	writeFiles(t, base, map[string]string{
		"a.go":      "package p\n\nimport \"fmt\"\n\nconst Rate = 5\n\nfunc Same() {}\n\nfunc Edited() int { return 1 }\n\nfunc (s *S) M() { fmt.Println() }\n\ntype S struct{}\n",
		"a_test.go": "package p\n\nfunc BenchmarkX() {}\n",
		"sub/b.go":  "package sub\n\nfunc Deep() {}\n",
	})
	writeFiles(t, head, map[string]string{
		"a.go":      "package p\n\nimport \"fmt\"\n\nconst Rate = 6\n\nfunc Same() {}\n\nfunc Edited() int { return 2 }\n\nfunc (s *S) M() { fmt.Println() }\n\ntype S struct{}\n\nfunc New() {}\n",
		"a_test.go": "package p\n\nfunc BenchmarkX() {}\n",
		"sub/b.go":  "package sub\n\nfunc Deep() { _ = 1 }\n",
	})
	src, err := PackageSources(base, false)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range src {
		names = append(names, s.Name)
	}
	if want := []string{"decl:Rate", "Same", "Edited", "S.M", "decl:S"}; !slices.Equal(names, want) {
		t.Errorf("names = %v, want %v", names, want)
	}
	if src[1].Src != "func Same() {}" {
		t.Errorf("Src = %q", src[1].Src)
	}

	headSrc, err := PackageSources(head, false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ChangedFuncs(src, headSrc), []string{"Edited", "New", "decl:Rate"}; !slices.Equal(got, want) {
		t.Errorf("ChangedFuncs = %v, want %v", got, want)
	}

	tests, err := PackageSources(base, true)
	if err != nil || len(tests) != 1 || tests[0].Name != "BenchmarkX" {
		t.Errorf("test sources = %v, %v", tests, err)
	}
	if _, err := PackageSources(filepath.Join(base, "missing"), false); err == nil {
		t.Error("a missing directory should fail")
	}
}

func TestSameTree(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	writeFiles(t, a, map[string]string{"in.txt": "x", "sub/deep.txt": "y"})
	writeFiles(t, b, map[string]string{"in.txt": "x", "sub/deep.txt": "y"})
	if same, err := SameTree(a, b); err != nil || !same {
		t.Errorf("identical: %v, %v", same, err)
	}
	writeFiles(t, b, map[string]string{"sub/deep.txt": "z"})
	if same, err := SameTree(a, b); err != nil || same {
		t.Errorf("modified: %v, %v", same, err)
	}
	missing := filepath.Join(t.TempDir(), "none")
	if same, err := SameTree(missing, filepath.Join(t.TempDir(), "none")); err != nil || !same {
		t.Errorf("both missing: %v, %v", same, err)
	}
	if same, err := SameTree(missing, a); err != nil || same {
		t.Errorf("one missing: %v, %v", same, err)
	}
}

func TestSameOutside(t *testing.T) {
	files := map[string]string{
		"go.mod":            "module m\n",
		"p/p.go":            "package p\n",
		"q/q.go":            "package q\n",
		"q/q_test.go":       "package q\n",
		"q/testdata/x.go":   "package x\n",
		".hidden/h.go":      "package h\n",
		"_skip/s.go":        "package s\n",
		"README.md":         "readme\n",
		"p/inner/deeper.go": "package inner\n",
	}
	a, b := t.TempDir(), t.TempDir()
	writeFiles(t, a, files)
	writeFiles(t, b, files)
	writeFiles(t, b, map[string]string{
		"p/p.go":          "package p // changed\n",
		"q/q_test.go":     "package q // changed\n",
		"q/testdata/x.go": "package x // changed\n",
		".hidden/h.go":    "package h // changed\n",
		"_skip/s.go":      "package s // changed\n",
		"README.md":       "changed\n",
	})
	if same, err := SameOutside(a, b, []string{"p"}); err != nil || !same {
		t.Errorf("changes in skipped or ignored places: %v, %v", same, err)
	}
	writeFiles(t, b, map[string]string{"p/inner/deeper.go": "package inner // changed\n"})
	if same, err := SameOutside(a, b, []string{"p"}); err != nil || same {
		t.Errorf("change in a subdirectory of a skipped one: %v, %v", same, err)
	}
	writeFiles(t, b, map[string]string{"p/inner/deeper.go": files["p/inner/deeper.go"], "q/q.go": "package q // changed\n"})
	if same, err := SameOutside(a, b, []string{"p"}); err != nil || same {
		t.Errorf("change in another package: %v, %v", same, err)
	}
	writeFiles(t, b, map[string]string{"q/q.go": files["q/q.go"], "go.mod": "module m\n\ngo 1.27\n"})
	if same, err := SameOutside(a, b, []string{"p", "q"}); err != nil || same {
		t.Errorf("go.mod changed: %v, %v", same, err)
	}
}

package explain

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/malo-42/benchwatch/internal/bench"
)

const fixture = "testdata/escape"

func needGo(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the go command")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not found in PATH")
	}
}

func TestCompilerLogFixture(t *testing.T) {
	needGo(t)
	out := filepath.Join(t.TempDir(), "log")
	if err := CompilerLog(t.Context(), fixture, ".", out); err != nil {
		t.Fatal(err)
	}
	decisions, err := ReadDecisions(out, fixture)
	if err != nil {
		t.Fatal(err)
	}
	has := func(kind, fn, msgPart string) *Decision {
		for i, d := range decisions {
			if d.Kind == kind && d.Func == fn && strings.Contains(d.Message, msgPart) {
				return &decisions[i]
			}
		}
		t.Errorf("no %s decision in %s with message containing %q", kind, fn, msgPart)
		return nil
	}
	for _, fn := range []string{"Copie", "Adresse", "Point.Norme", "Garder"} {
		if d := has(KindInline, fn, ""); d != nil && (d.Cost <= 0 || d.Message != "") {
			t.Errorf("inline %s: cost %d, message %q", fn, d.Cost, d.Message)
		}
	}
	has(KindEscape, "Adresse", "escapes to heap")
	has(KindLeak, "Garder", "leaks")
	has(KindNoInline, "Bloquee", "marked go:noinline")
	for _, d := range decisions {
		if d.File != "esc.go" || d.Package != "example.com/escape" || d.Line < 1 || d.Col < 1 {
			t.Errorf("unexpected decision %+v", d)
		}
		if d.Kind == KindEscape && d.Message == "" {
			t.Errorf("escape without message kept: %+v", d)
		}
	}
	if _, err := os.Stat(filepath.Join(fixture, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Error("go build wrote a binary into the fixture")
	}
}

// TestCompilerLogCache documents why the log directory must be new: with a
// path already used, go build reuses its cache and writes nothing.
func TestCompilerLogCache(t *testing.T) {
	needGo(t)
	out := filepath.Join(t.TempDir(), "log")
	for i := range 2 {
		if err := os.RemoveAll(out); err != nil {
			t.Fatal(err)
		}
		if err := CompilerLog(t.Context(), fixture, ".", out); err != nil {
			t.Fatal(err)
		}
		_, err := os.Stat(out)
		if i == 1 && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("second run with the same directory wrote a log (err = %v)", err)
		}
	}
}

func TestCompilerLogError(t *testing.T) {
	needGo(t)
	err := CompilerLog(t.Context(), fixture, "./absent", filepath.Join(t.TempDir(), "log"))
	var ce *bench.CmdError
	if !errors.As(err, &ce) {
		t.Errorf("err = %v, want a *bench.CmdError", err)
	}
}

func writeLog(t *testing.T, lines ...string) (outDir, moduleDir string) {
	t.Helper()
	moduleDir = t.TempDir()
	src := filepath.Join(moduleDir, "kv.go")
	if err := os.WriteFile(src, []byte("package kv\n\nfunc F() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outDir = t.TempDir()
	dir := filepath.Join(outDir, "example.com%2Fkv")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := strings.ReplaceAll(strings.Join(lines, "\n"), "SRC", src)
	if err := os.WriteFile(filepath.Join(dir, "kv.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return outDir, moduleDir
}

const header = `{"version":0,"package":"example.com/kv","file":"SRC"}`

func TestReadDecisionsBadLogs(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
	}{
		{"empty", []string{""}},
		{"version 1", []string{`{"version":1,"package":"example.com/kv","file":"SRC"}`}},
		{"cut line", []string{header, `{"range":{"start":{"line":3,"charac`}},
		{"too long", []string{header, strings.Repeat("x", 2<<20)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, mod := writeLog(t, tt.lines...)
			_, err := ReadDecisions(out, mod)
			if !errors.Is(err, ErrBadLog) {
				t.Fatalf("err = %v, want ErrBadLog", err)
			}
			if !strings.HasPrefix(err.Error(), "explain: unreadable compiler log: kv.json: ") {
				t.Errorf("message = %q", err)
			}
		})
	}
}

func TestReadDecisionsLongLine(t *testing.T) {
	long := `{"range":{"start":{"line":3,"character":6}},"code":"cannotInlineFunction","message":"function too complex: cost 92 exceeds budget 80` +
		strings.Repeat(" ", 200<<10) + `"}`
	out, mod := writeLog(t, header,
		long,
		`{"range":{"start":{"line":3,"character":6}},"code":"isInBounds","message":""}`,
		`{"range":{"start":{"line":3,"character":9}},"code":"escape","message":""}`,
	)
	got, err := ReadDecisions(out, mod)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Kind != KindNoInline || got[0].Cost != 92 || got[0].Func != "F" || got[0].File != "kv.go" {
		t.Errorf("decisions = %+v", got)
	}
}

func TestReadDecisionsOutsideModule(t *testing.T) {
	out, _ := writeLog(t, header, `{"range":{"start":{"line":3,"character":6}},"code":"canInlineFunction","message":"cost: 2"}`)
	got, err := ReadDecisions(out, t.TempDir())
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want the file skipped", got, err)
	}
}

func TestParseCost(t *testing.T) {
	for msg, want := range map[string]int{
		"cost: 20": 20,
		"function too complex: cost 92 exceeds budget 80": 92,
		"marked go:noinline":                              0,
		"":                                                0,
	} {
		if got := parseCost(msg); got != want {
			t.Errorf("parseCost(%q) = %d, want %d", msg, got, want)
		}
	}
}

// TestCompilerLogPaths covers unusual locations: a log directory with a
// space, and a module reached through a symbolic link.
func TestCompilerLogPaths(t *testing.T) {
	needGo(t)
	tmp := t.TempDir()
	mod := filepath.Join(tmp, "real")
	if err := os.CopyFS(mod, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(tmp, "link")
	if err := os.Symlink(mod, link); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(tmp, "with space", "log")
	if err := CompilerLog(t.Context(), link, ".", out); err != nil {
		t.Fatal(err)
	}
	decisions, err := ReadDecisions(out, link)
	if err != nil {
		t.Fatal(err)
	}
	if len(decisions) == 0 {
		t.Fatal("no decision read through the symbolic link")
	}
	for _, d := range decisions {
		if d.File != "esc.go" {
			t.Errorf("File = %q, want esc.go", d.File)
		}
	}
}

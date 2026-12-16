package explain

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// The four kinds of compiler decisions.
const (
	KindEscape   = "escape"   // a value escapes to the heap
	KindLeak     = "leak"     // a parameter leaks (to the heap or the result)
	KindInline   = "inline"   // a function can be inlined
	KindNoInline = "noinline" // a function cannot be inlined
)

// kinds maps the diagnostic codes of the compiler to decision kinds.
var kinds = map[string]string{
	"escape":               KindEscape,
	"leak":                 KindLeak,
	"canInlineFunction":    KindInline,
	"cannotInlineFunction": KindNoInline,
}

// maxLogLine is the longest line accepted in a compiler log.
const maxLogLine = 1 << 20

// ErrBadLog is returned when a file of the compiler log is empty, malformed
// or of another version.
var ErrBadLog = errors.New("explain: unreadable compiler log")

// Decision is one decision of the compiler.
type Decision struct {
	Kind    string `json:"kind"`             // one of the four kinds
	Package string `json:"package"`          // import path, read from the header
	File    string `json:"file"`             // relative to the module, with slashes
	Line    int    `json:"line"`             // from 1
	Col     int    `json:"col"`              // from 1
	Func    string `json:"func"`             // function containing the line (see Funcs), or ""
	Message string `json:"message,omitzero"` // compiler message; always empty for inline
	Cost    int    `json:"cost,omitzero"`    // inline and noinline: the integer after "cost:" or "cost"
}

// CompilerLog runs, in moduleDir and with bench.Exec:
//
//	go build -o /dev/null -gcflags=-json=0,<outDir> <pkg>
//
// (os.DevNull for /dev/null). pkg is a path or a pattern like "./...".
// outDir must never have been used before: otherwise the go build cache may
// write nothing. go splits -gcflags on spaces, so a path with spaces is
// given as a file:// URI. A compilation error gives a *CmdError.
//
// CompilerLog is Runner{Exec: bench.Exec}.CompilerLog.
func CompilerLog(ctx context.Context, moduleDir, pkg, outDir string) error {
	return local.CompilerLog(ctx, moduleDir, pkg, outDir)
}

// CompilerLog is the function CompilerLog, with r.Exec running go build.
func (r Runner) CompilerLog(ctx context.Context, moduleDir, pkg, outDir string) error {
	abs, err := filepath.Abs(outDir)
	if err != nil {
		return fmt.Errorf("explain: log directory: %w", err)
	}
	dest := abs
	if strings.ContainsAny(abs, " \t\n") {
		dest = (&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String()
	}
	_, err = r.Exec(ctx, moduleDir, nil, "go", "build", "-o", os.DevNull, "-gcflags=-json=0,"+dest, pkg)
	return err
}

type logHeader struct {
	Version int    `json:"version"`
	Package string `json:"package"`
	File    string `json:"file"`
}

type logPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

type logDiagnostic struct {
	Range struct {
		Start logPosition `json:"start"`
	} `json:"range"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ReadDecisions walks outDir and reads each .json file, line by line (lines
// up to 1 MiB). The header gives the source file: if it is not absolute or
// is outside moduleDir, the file is skipped. Each diagnostic with one of the
// four codes becomes a Decision (others, and "escape" without a message,
// are ignored), whose Func comes from Funcs, called once per source file.
// Order: that of WalkDir, then of the file. A read error returns ErrBadLog
// wrapped with the file name: "explain: unreadable compiler log: kv.json: …".
func ReadDecisions(outDir, moduleDir string) ([]Decision, error) {
	moduleDir, err := filepath.Abs(moduleDir)
	if err != nil {
		return nil, err
	}
	funcs := make(map[string][]FuncSpan) // by absolute source path
	var decisions []Decision
	err = filepath.WalkDir(outDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".json" {
			return nil
		}
		found, err := readLogFile(path, moduleDir, funcs)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrBadLog, d.Name(), err)
		}
		decisions = append(decisions, found...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return decisions, nil
}

var errSkip = errors.New("skip file")

func readLogFile(path, moduleDir string, funcs map[string][]FuncSpan) ([]Decision, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(nil, maxLogLine)
	if !sc.Scan() {
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("empty file")
	}
	var h logHeader
	if err := json.Unmarshal(sc.Bytes(), &h); err != nil {
		return nil, fmt.Errorf("header: %w", err)
	}
	if h.Version != 0 {
		return nil, fmt.Errorf("unsupported version %d", h.Version)
	}
	rel, err := relativeSource(h.File, moduleDir)
	if errors.Is(err, errSkip) {
		return nil, nil
	}

	spans, ok := funcs[h.File]
	if !ok {
		spans, err = Funcs(h.File)
		if err != nil {
			return nil, err
		}
		funcs[h.File] = spans
	}

	var decisions []Decision
	for sc.Scan() {
		var diag logDiagnostic
		if err := json.Unmarshal(sc.Bytes(), &diag); err != nil {
			return nil, err
		}
		kind, ok := kinds[diag.Code]
		if !ok || (kind == KindEscape && diag.Message == "") {
			continue
		}
		line := diag.Range.Start.Line
		d := Decision{
			Kind:    kind,
			Package: h.Package,
			File:    rel,
			Line:    line,
			Col:     diag.Range.Start.Character,
			Func:    funcAt(spans, line),
			Message: diag.Message,
		}
		if kind == KindInline || kind == KindNoInline {
			d.Cost = parseCost(diag.Message)
		}
		if kind == KindInline {
			d.Message = ""
		}
		decisions = append(decisions, d)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return decisions, nil
}

// relativeSource returns file relative to moduleDir with slashes, or errSkip
// if file is not absolute or lies outside moduleDir.
func relativeSource(file, moduleDir string) (string, error) {
	if !filepath.IsAbs(file) {
		return "", errSkip
	}
	rel, err := filepath.Rel(moduleDir, file)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errSkip
	}
	return filepath.ToSlash(rel), nil
}

var costRE = regexp.MustCompile(`cost:? (\d+)`)

// parseCost returns the integer after "cost:" or "cost" in msg, or 0.
func parseCost(msg string) int {
	m := costRE.FindStringSubmatch(msg)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

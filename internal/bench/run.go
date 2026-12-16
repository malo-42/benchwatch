package bench

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	// DefaultRunTimeout is the timeout of Run when none is given.
	DefaultRunTimeout = 10 * time.Minute
	// KillDelay is the WaitDelay of every command.
	KillDelay = 2 * time.Second
	// maxOutput is the number of output bytes kept in a CmdError.
	maxOutput = 4096
)

// ErrNoTests is returned by Compile when the package has no test file.
var ErrNoTests = errors.New("bench: no test files")

// Binary is a test binary ready to run.
type Binary struct {
	Path    string `json:"path"`    // absolute path of the binary
	Package string `json:"package"` // import path of the package
	Dir     string `json:"dir"`     // absolute directory of the package, where the binary runs
}

// RunOptions are the settings of one run.
type RunOptions struct {
	Bench     string        `json:"bench"`     // regexp for -test.bench; empty means "."
	BenchTime string        `json:"benchtime"` // -test.benchtime, like 1s or 100x; empty means Go's default
	Count     int           `json:"count"`     // -test.count; 0 means 1
	Procs     int           `json:"procs"`     // -test.cpu and GOMAXPROCS; 0 means unset
	Timeout   time.Duration `json:"timeout"`   // timeout of the whole run; 0 means DefaultRunTimeout
}

// CmdError reports a command that failed or whose context ended.
type CmdError struct {
	Args   []string // the program, then its arguments
	Output string   // at most the last 4096 bytes of stdout followed by stderr
	Err    error    // the cause: ctx.Err() if the context ended
}

// Error returns `bench: "<command>": <cause>`,
// for example `bench: "go test -c -o /tmp/f.test .": exit status 1`.
func (e *CmdError) Error() string {
	return fmt.Sprintf("bench: %q: %v", strings.Join(e.Args, " "), e.Err)
}

// Unwrap returns the cause of the error, e.Err.
func (e *CmdError) Unwrap() error {
	return e.Err
}

// command runs name with args in dir and returns its standard output. The
// command is cancelled with ctx: its whole process group is killed, and
// waiting for its output is bounded by KillDelay. env is added to the
// environment of the current process. Every failure is a *CmdError.
func command(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), env...)
	if abs, err := filepath.Abs(dir); err == nil {
		// With an explicit Env, exec keeps our PWD. Tools that trust PWD,
		// like go, would then see dir through its resolved path, not the
		// one we use, if it goes through a symbolic link.
		cmd.Env = append(cmd.Env, "PWD="+abs)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// A negative pid targets the whole process group.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = KillDelay
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		out := append(stdout.Bytes(), stderr.Bytes()...)
		if len(out) > maxOutput {
			out = out[len(out)-maxOutput:]
		}
		return nil, &CmdError{Args: append([]string{name}, args...), Output: string(out), Err: err}
	}
	return stdout.Bytes(), nil
}

// Compile compiles the test binary of package pkg of the module located in
// moduleDir, with "go test -c -o <out> <pkg>" run in moduleDir.
// pkg is an import path or a relative path like "./internal/bench".
// out is first made absolute. Before compiling, Compile asks "go list" for
// the import path, the directory and the test files of the package. Without
// test files, it returns ErrNoTests wrapped with the import path:
// "bench: no test files: example.com/x/y".
// A failing command gives a *CmdError.
//
// Compile is Runner{Exec: Exec}.Compile.
func Compile(ctx context.Context, moduleDir, pkg, out string) (Binary, error) {
	return local.Compile(ctx, moduleDir, pkg, out)
}

// Compile is the function Compile, with r.Exec running the commands.
func (r Runner) Compile(ctx context.Context, moduleDir, pkg, out string) (Binary, error) {
	out, err := filepath.Abs(out)
	if err != nil {
		return Binary{}, fmt.Errorf("bench: output path: %w", err)
	}
	const format = "{{.ImportPath}}\t{{.Dir}}\t{{len .TestGoFiles}}\t{{len .XTestGoFiles}}"
	listed, err := r.Exec(ctx, moduleDir, nil, "go", "list", "-f", format, pkg)
	if err != nil {
		return Binary{}, err
	}
	fields := strings.Split(strings.TrimSpace(string(listed)), "\t")
	if len(fields) != 4 {
		return Binary{}, fmt.Errorf("bench: unexpected go list output %q", listed)
	}
	importPath, dir := fields[0], fields[1]
	if fields[2] == "0" && fields[3] == "0" {
		return Binary{}, fmt.Errorf("%w: %s", ErrNoTests, importPath)
	}
	if _, err := r.Exec(ctx, moduleDir, nil, "go", "test", "-c", "-o", out, pkg); err != nil {
		return Binary{}, err
	}
	return Binary{Path: out, Package: importPath, Dir: dir}, nil
}

// Run runs bin.Path in bin.Dir and returns the results read by Parse from
// its standard output. Empty values of opts take their default (see
// RunOptions). The arguments are, in this order:
//
//	-test.run=^$ -test.bench=<Bench> -test.benchmem -test.count=<Count>
//
// followed by -test.benchtime=<BenchTime> if BenchTime is not empty, then
// by -test.cpu=<Procs> if Procs > 0; GOMAXPROCS=<Procs> is then added to
// the environment. The whole run is limited to Timeout, on top of any
// deadline of ctx. On failure or timeout, Run returns a *CmdError; an error
// from Parse is returned as is.
//
// Run is Runner{Exec: Exec}.Run.
func Run(ctx context.Context, bin Binary, opts RunOptions) ([]Result, error) {
	return local.Run(ctx, bin, opts)
}

// Run is the function Run, with r.Exec running the commands.
func (r Runner) Run(ctx context.Context, bin Binary, opts RunOptions) ([]Result, error) {
	if opts.Bench == "" {
		opts.Bench = "."
	}
	if opts.Count == 0 {
		opts.Count = 1
	}
	if opts.Timeout == 0 {
		opts.Timeout = DefaultRunTimeout
	}
	args := []string{
		"-test.run=^$",
		"-test.bench=" + opts.Bench,
		"-test.benchmem",
		"-test.count=" + strconv.Itoa(opts.Count),
	}
	if opts.BenchTime != "" {
		args = append(args, "-test.benchtime="+opts.BenchTime)
	}
	var env []string
	if opts.Procs > 0 {
		procs := strconv.Itoa(opts.Procs)
		args = append(args, "-test.cpu="+procs)
		env = append(env, "GOMAXPROCS="+procs)
	}

	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()
	out, err := r.Exec(ctx, bin.Dir, env, bin.Path, args...)
	if err != nil {
		return nil, err
	}
	return Parse(bytes.NewReader(out))
}

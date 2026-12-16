package bench

import "context"

// Exec runs the command name with args in the directory dir, with the
// environment of the process completed by env, following the rules of
// command: cancellable with ctx, own process group killed on cancellation,
// bounded wait. It returns the standard output, or a *CmdError.
func Exec(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	return command(ctx, dir, env, name, args...)
}

// ExecFunc runs the command name with args in the directory dir, with env
// added to its environment, and returns its standard output. Exec runs it
// on this machine; sandbox.(*Docker).Exec runs it in a container.
type ExecFunc func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)

// Runner compiles and runs benchmarks with its Exec function. The functions
// of this package with the same names are those of Runner{Exec: Exec}.
type Runner struct {
	Exec ExecFunc
}

// local runs every command on this machine.
var local = Runner{Exec: Exec}

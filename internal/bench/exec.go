package bench

import "context"

// Exec runs the command name with args in the directory dir, with the
// environment of the process completed by env, following the rules of
// command: cancellable with ctx, own process group killed on cancellation,
// bounded wait. It returns the standard output, or a *CmdError.
func Exec(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	return command(ctx, dir, env, name, args...)
}

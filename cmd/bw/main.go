// Bw compares the performance of two versions of Go code.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
)

func main() {
	// SIGPIPE (bw compare 2>&1 | head -1, once head has exited) stops the
	// work like Ctrl+C, so that the temporary directories are still removed.
	// Output to a closed pipe is dropped quietly (quietPipe).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGPIPE)
	code := run(ctx, os.Args[1:], quietPipe{os.Stdout}, os.Stderr)
	stop()
	os.Exit(code)
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `Usage: bw <command>

Commands:
  compare   Compare the performance of two versions of the code
  compiler  Show the compiler decisions that changed
  profile   Compare the profiles of a benchmark
  comment   Publish a report as a pull request comment
  version   Show the bw version
  help      Show this help
`)
}

// run picks the command from args[0] (args without the program name) and
// returns its exit code. "help", "-h" and "--help" write the help on stdout
// and return 0. Without arguments, it writes the help on stderr and returns
// 2. With an unknown command, it writes on stderr `bw: unknown command "x"`,
// an empty line, then the help, and returns 2.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	switch args[0] {
	case "compare":
		return runCompare(ctx, args[1:], stdout, stderr)
	case "compiler":
		return runCompiler(ctx, args[1:], stdout, stderr)
	case "profile":
		return runProfile(ctx, args[1:], stdout, stderr)
	case "comment":
		return runComment(ctx, args[1:], stdout, stderr)
	case "version":
		info, ok := debug.ReadBuildInfo()
		_, _ = fmt.Fprintln(stdout, versionString(info, ok))
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "bw: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

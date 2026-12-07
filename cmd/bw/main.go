// Bw compares the performance of two veresions of Go code.
package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: bw <command>")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Commands:")
	_, _ = fmt.Fprintln(w, "  version   Show bw version")
	_, _ = fmt.Fprintln(w, "  help      Show this help")
}

func main() {
	if len(os.Args) < 2 {
		printUsage(os.Stderr)
		os.Exit(2)
	}
	switch os.Args[1] {
	case "version":
		info, ok := debug.ReadBuildInfo()
		if !ok {
			info = nil
		}
		_, _ = fmt.Println(versionLine(info))
	case "help", "-h", "--help":
		printUsage(os.Stdout)
	default:
		_, _ = fmt.Fprintf(os.Stderr, "bw: unknown command %q\n", os.Args[1])
		_, _ = fmt.Fprintln(os.Stderr)
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

package main

import (
	"fmt"
	"io"
	"os"
	"runtime/debug"
)

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: bw <command>")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  version   Show bw version")
	fmt.Fprintln(w, "  help      Show this help")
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
		fmt.Println(versionLine(info))
	case "help", "-h", "--help":
		printUsage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "bw: unknown command %q\n", os.Args[1])
		fmt.Fprintln(os.Stderr)
		printUsage(os.Stderr)
		os.Exit(2)
	}
}

package main

import (
	"fmt"
	"os"
	"strings"

	_ "inferyard/internal/embedded"
)

var version = "0.0.49"

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprintln(os.Stdout, "inferyard (Go core W0 foundation)")
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard [--version]")
		return 0
	}
	if args[0] == "--version" || args[0] == "-V" || args[0] == "version" {
		v := strings.TrimPrefix(strings.TrimSpace(version), "v")
		_, _ = fmt.Fprintf(os.Stdout, "inferyard %s\n", v)
		return 0
	}
	_, _ = fmt.Fprintf(os.Stderr, "unsupported command: %s\n", args[0])
	return 2
}

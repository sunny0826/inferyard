package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/matrix"
)

func runMCP(args []string) int {
	const cmd = "mcp"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}

	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	srv := matrix.NewMCPServer(ver)
	if err := srv.Serve(os.Stdin, os.Stdout); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "mcp server error: %v\n", err)
		return exitError
	}
	return exitOK
}

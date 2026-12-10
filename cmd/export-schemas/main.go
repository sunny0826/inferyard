package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/contracts/schemas"
)

func main() {
	checkOnly := flag.Bool("check", false, "check exported schema files for drift without writing")
	targetDir := flag.String("dir", "cli/schemas", "directory containing exported *.schema.json files")
	flag.Parse()

	stale, err := schemas.Export(*targetDir, *checkOnly)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "export-schemas error: %v\n", err)
		os.Exit(1)
	}
	if len(stale) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "stale schemas: %s\n", strings.Join(stale, ", "))
		os.Exit(1)
	}
}

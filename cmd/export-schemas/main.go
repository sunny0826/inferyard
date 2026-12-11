package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"inferyard/internal/contracts/schemas"
)

func main() {
	checkOnly := flag.Bool("check", false, "verify root schemas/*.schema.json file set, format, compilation, and embedded parity")
	targetDir := flag.String("dir", "schemas", "directory containing the source-of-truth *.schema.json contracts")
	validateSchema := flag.String("validate-schema", "", "validate --file against a named schema or schema file path")
	filePath := flag.String("file", "", "JSON file to validate when --validate-schema is set")
	flag.Parse()

	if strings.TrimSpace(*validateSchema) != "" {
		runValidateDocument(strings.TrimSpace(*validateSchema), strings.TrimSpace(*filePath))
		return
	}
	runCheckDirectory(*targetDir, *checkOnly)
}

func runValidateDocument(schemaRef, filePath string) {
	if filePath == "" {
		_, _ = fmt.Fprintln(os.Stderr, "export-schemas error: --file is required with --validate-schema")
		os.Exit(2)
	}
	if err := schemas.ValidateJSONFile(schemaRef, filePath); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "export-schemas error: %v\n", err)
		os.Exit(1)
	}
}

func runCheckDirectory(targetDir string, verifyEmbedded bool) {
	var (
		issues []string
		err    error
	)
	if verifyEmbedded {
		issues, err = schemas.CheckParity(targetDir)
	} else {
		issues, err = schemas.ValidateDir(targetDir)
	}
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "export-schemas error: %v\n", err)
		os.Exit(1)
	}
	if len(issues) > 0 {
		_, _ = fmt.Fprintf(os.Stderr, "schema directory mismatch: %s\n", strings.Join(issues, ", "))
		os.Exit(1)
	}
}

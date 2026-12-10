package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"inferyard/internal/reporting"
)

func runPublic(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("public", "expected subcommand: package | plan")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard public <package | plan> [options]")
		return exitOK
	}
	switch args[0] {
	case "package":
		return runPublicPackage(args[1:])
	case "plan":
		return runPublicPlan(args[1:])
	default:
		return emitArgumentError("public", "unknown subcommand: "+args[0])
	}
}

func runPublicPackage(args []string) int {
	fs := flag.NewFlagSet("public package", flag.ContinueOnError)
	runPath := fs.String("run", "", "sealed run directory (required)")
	outDir := fs.String("out", "", "new output directory (required)")
	if code, ok := parseFlagSet(fs, "public package", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("public package", "unexpected positional arguments")
	}
	resolvedRun := canonicalPath(*runPath)
	resolvedOut := canonicalPath(*outDir)
	if resolvedRun == "" || resolvedOut == "" {
		return emitArgumentError("public package", "--run and --out are required")
	}
	manifest, err := reporting.WritePublicPackage(context.Background(), resolvedRun, resolvedOut)
	if err != nil {
		return handleContractOrIOError("public package", err)
	}
	return emitResult(exitOK, commandResult{
		Command:      "public package",
		Status:       "exported",
		Completeness: "complete",
		RunID:        nil,
		EvidenceDir:  nil,
		Limitations:  reporting.PublicLimits(),
		Details:      manifest,
	})
}

func runPublicPlan(args []string) int {
	fs := flag.NewFlagSet("public plan", flag.ContinueOnError)
	runPath := fs.String("run", "", "public candidate package directory (required)")
	configPath := fs.String("config", "", "local configuration TOML/JSON path (required)")
	outDir := fs.String("out", "", "new private output directory (required)")
	if code, ok := parseFlagSet(fs, "public plan", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("public plan", "unexpected positional arguments")
	}
	resolvedRun := canonicalPath(*runPath)
	resolvedCfg := canonicalPath(*configPath)
	resolvedOut := canonicalPath(*outDir)
	if resolvedRun == "" || resolvedCfg == "" || resolvedOut == "" {
		return emitArgumentError("public plan", "--run, --config, and --out are required")
	}
	lineage, limits, err := reporting.WritePublicPlan(
		context.Background(), resolvedRun, resolvedCfg, resolvedOut,
	)
	if err != nil {
		return handleContractOrIOError("public plan", err)
	}
	return emitResult(exitOK, commandResult{
		Command:      "public plan",
		Status:       "planned",
		Completeness: "incomplete",
		RunID:        nil,
		EvidenceDir:  &resolvedOut,
		Limitations:  limits,
		Details:      lineage,
	})
}

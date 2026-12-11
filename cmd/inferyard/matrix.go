package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"inferyard/internal/matrix"
)

func runMatrix(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("matrix", "expected subcommand: run")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard matrix <run> [options]")
		return exitOK
	}
	switch args[0] {
	case "run":
		return runMatrixRun(args[1:])
	default:
		return emitArgumentError("matrix", "unknown subcommand: "+args[0])
	}
}

func runMatrixRun(args []string) int {
	const cmd = "matrix run"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	planFlag := fs.String("plan", "", "path to matrix_plan JSON file (required)")
	outFlag := fs.String("out", "", "new directory, or the same one to resume (required)")
	jsonFlag := fs.Bool("json", false, "emit JSON result")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, cmd, boolFlagCheck{"json", jsonFlag}); !ok {
		return code
	}
	if !flagWasSet(fs, "plan") {
		return emitArgumentError(cmd, "--plan is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError(cmd, "--out is required")
	}

	resolvedPlan, err := resolveExecPath(*planFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}
	resolvedOut, err := resolveExecPath(*outFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	code, env, err := matrix.ExecuteMatrixRun(ctx, matrix.ExecuteOptions{
		PlanPath: resolvedPlan,
		OutDir:   resolvedOut,
		Version:  ver,
		Stderr:   os.Stderr,
	})
	if err != nil {
		return handleExecutionError(cmd, err)
	}
	var det any
	if len(env.Details) > 0 {
		det = env.Details
	}
	return emitResult(code, commandResult{
		Command:      env.Command,
		Status:       env.Status,
		Completeness: env.Completeness,
		EvidenceDir:  env.EvidenceDir,
		Limitations:  env.Limitations,
		Details:      det,
	})
}

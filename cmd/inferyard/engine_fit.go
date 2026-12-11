package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"inferyard/internal/engines"
	"inferyard/internal/reporting"
)

var validDiagnosticEngines = map[string]bool{
	"vllm":       true,
	"llama-cpp":  true,
	"mlx-lm":     true,
	"ollama":     true,
	"polystrata": true,
	"strata":     true,
}

func emitEngineFitReportingResult(cmd string, exec reporting.EngineFitExecution) int {
	if exec.Stderr != "" {
		_, _ = fmt.Fprint(os.Stderr, exec.Stderr)
	}
	var evDir *string
	if exec.EvidenceDir != "" {
		d := exec.EvidenceDir
		evDir = &d
	}
	var det any
	if len(exec.Details) > 0 {
		det = exec.Details
	}
	return emitResult(exec.ExitCode, commandResult{
		Command:      cmd,
		Status:       exec.Status,
		Completeness: exec.Completeness,
		EvidenceDir:  evDir,
		Limitations:  exec.Limitations,
		Details:      det,
	})
}

func runEngineFit(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("engine-fit", "expected subcommand: engines | plan | run | compare | verify")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard engine-fit <engines | plan | run | compare | verify> [options]")
		return exitOK
	}
	switch args[0] {
	case "engines":
		return runEngineFitEngines(args[1:])
	case "plan":
		return runEngineFitPlan(args[1:])
	case "run":
		return runEngineFitRun(args[1:])
	case "compare":
		return runEngineFitCompare(args[1:])
	case "verify":
		return runEngineFitVerify(args[1:])
	default:
		return emitArgumentError("engine-fit", "unknown subcommand: "+args[0])
	}
}

func runEngineFitEngines(args []string) int {
	fs := flag.NewFlagSet("engine-fit engines", flag.ContinueOnError)
	if code, ok := parseFlagSet(fs, "engine-fit engines", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine-fit engines", "unexpected positional arguments")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exec, err := engines.EngineFitEngines(ctx, "")
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) ||
		(exec != nil && exec.ExitCode == exitInterrupted) {
		return emitEngineCancelled("engine-fit engines")
	}
	if err != nil || exec == nil {
		return emitEngineIOError("engine-fit engines", "local input/output error; check file accessibility")
	}
	if exec.ExitCode == exitError {
		_, _ = fmt.Fprintln(os.Stderr, "local input/output error; check file accessibility")
	}
	return emitResult(exec.ExitCode, commandResult{
		Command:      "engine-fit engines",
		Status:       exec.Status,
		Completeness: exec.Completeness,
		Limitations:  exec.Limitations,
		Details:      exec.Details,
	})
}

func runEngineFitVerify(args []string) int {
	const cmd = "engine-fit verify"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	pathFlag := fs.String("path", "", "sealed or partial engine-fit artifact directory (required)")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if !flagWasSet(fs, "path") {
		return emitArgumentError(cmd, "--path is required")
	}

	absPath, err := preserveLinkPath(*pathFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	exec := reporting.ExecuteEngineFitVerify(ctx, absPath)
	if exec.EvidenceDir != "" {
		exec.EvidenceDir = absPath
	}
	return emitEngineFitReportingResult(cmd, exec)
}

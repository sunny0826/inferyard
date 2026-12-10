package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"inferyard/internal/engines"
)

func runEngineFit(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("engine-fit", "expected subcommand: engines")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard engine-fit <engines> [options]")
		return exitOK
	}
	switch args[0] {
	case "engines":
		return runEngineFitEngines(args[1:])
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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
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

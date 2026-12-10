package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"inferyard/internal/platforms"
)

func runAssets(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("assets", "expected subcommand: scan")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard assets <scan> [options]")
		return exitOK
	}
	switch args[0] {
	case "scan":
		return runAssetsScan(args[1:])
	default:
		return emitArgumentError("assets", "unknown subcommand: "+args[0])
	}
}

func runAssetsScan(args []string) int {
	fs := flag.NewFlagSet("assets scan", flag.ContinueOnError)
	var modelsRoots stringSliceFlag
	var engineRoots stringSliceFlag
	fs.Var(&modelsRoots, "models-root", "local model root directory to scan (repeatable)")
	fs.Var(&engineRoots, "engine-root", "local engine root directory to scan (repeatable)")
	includeMeta := fs.Bool(
		"include-engine-meta",
		false,
		"include normalized family, version, distribution, and managed metadata for engines",
	)
	if code, ok := parseFlagSet(fs, "assets scan", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("assets scan", "unexpected positional arguments")
	}
	if flagWasSet(fs, "include-engine-meta") && !*includeMeta {
		return emitArgumentError("assets scan", "--include-engine-meta does not accept false")
	}

	absModels, err := preserveLinkPaths([]string(modelsRoots))
	if err != nil {
		return emitAssetScanIOError("io_error")
	}
	absEngines, err := preserveLinkPaths([]string(engineRoots))
	if err != nil {
		return emitAssetScanIOError("io_error")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	exec, err := platforms.ScanAssets(ctx, platforms.ScanAssetsOptions{
		ModelsRoots:       absModels,
		EngineRoots:       absEngines,
		IncludeEngineMeta: *includeMeta,
	})
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return emitResult(exitInterrupted, commandResult{
			Command:      "assets scan",
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
		})
	}
	if err != nil || exec == nil {
		return emitAssetScanIOError("io_error")
	}
	if exec.ExitCode == exitError {
		reason := strings.TrimSpace(exec.ErrReason)
		if reason == "" {
			reason = "io_error"
		}
		_, _ = fmt.Fprintf(os.Stderr, "asset scan failed: %s\n", reason)
	}
	return emitResult(exec.ExitCode, commandResult{
		Command:      "assets scan",
		Status:       exec.Status,
		Completeness: exec.Completeness,
		Limitations:  exec.Limitations,
		Details:      exec.Details,
	})
}

func emitAssetScanIOError(reason string) int {
	_, _ = fmt.Fprintf(os.Stderr, "asset scan failed: %s\n", reason)
	return emitResult(exitError, commandResult{
		Command:      "assets scan",
		Status:       "error",
		Completeness: "incomplete",
		Limitations:  []string{reason},
		Details:      nil,
	})
}

package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"inferyard/internal/extensions"
)

func runExtension(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("extension", "expected subcommand: freeze | run | replay")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard extension <freeze | run | replay> [options]")
		return exitOK
	}
	switch args[0] {
	case "freeze":
		return runExtensionFreeze(args[1:])
	case "run":
		return runExtensionRun(args[1:])
	case "replay":
		return runExtensionReplay(args[1:])
	default:
		return emitArgumentError("extension", "unknown subcommand: "+args[0])
	}
}

func emitExtensionResult(res extensions.Result) int {
	if res.Stderr != "" {
		_, _ = fmt.Fprint(os.Stderr, res.Stderr)
	}
	var det any
	if len(res.Details) > 0 {
		det = res.Details
	}
	return emitResult(res.ExitCode, commandResult{
		Command:      res.Command,
		Status:       res.Status,
		Completeness: res.Completeness,
		RunID:        res.RunID,
		EvidenceDir:  res.EvidenceDir,
		Limitations:  res.Limitations,
		Details:      det,
	})
}

func runExtensionFreeze(args []string) int {
	fs := flag.NewFlagSet("extension freeze", flag.ContinueOnError)
	specFlag := fs.String("spec", "", "extension spec JSON path (required)")
	configFlag := fs.String("config", "", "configuration TOML/JSON path (required)")
	outFlag := fs.String("out", "", "new output directory (required)")
	if code, ok := parseFlagSet(fs, "extension freeze", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("extension freeze", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "spec") || !flagWasSet(fs, "config") || !flagWasSet(fs, "out") {
		return emitArgumentError("extension freeze", "--spec, --config, and --out are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := extensions.FreezeExtension(ctx, extensions.FreezeOptions{
		SpecPath:    *specFlag,
		ConfigPath:  *configFlag,
		OutDir:      *outFlag,
		ToolVersion: cliToolVersion(),
	})
	return emitExtensionResult(res)
}

func runExtensionReplay(args []string) int {
	fs := flag.NewFlagSet("extension replay", flag.ContinueOnError)
	packetFlag := fs.String("packet", "", "offline fixture extension packet JSON path (required)")
	outFlag := fs.String("out", "", "output root directory (required)")
	if code, ok := parseFlagSet(fs, "extension replay", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("extension replay", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "packet") || !flagWasSet(fs, "out") {
		return emitArgumentError("extension replay", "--packet and --out are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := extensions.ReplayExtension(ctx, extensions.ReplayOptions{
		PacketPath:  *packetFlag,
		OutDir:      *outFlag,
		ToolVersion: cliToolVersion(),
	})
	return emitExtensionResult(res)
}

func runExtensionRun(args []string) int {
	fs := flag.NewFlagSet("extension run", flag.ContinueOnError)
	planFlag := fs.String("plan", "", "frozen extension plan.json path (required)")
	configFlag := fs.String("config", "", "configuration TOML/JSON path (required)")
	outFlag := fs.String("out", "", "output root directory (required)")
	if code, ok := parseFlagSet(fs, "extension run", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("extension run", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "plan") || !flagWasSet(fs, "config") || !flagWasSet(fs, "out") {
		return emitArgumentError("extension run", "--plan, --config, and --out are required")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	res := extensions.RunExtension(ctx, extensions.RunOptions{
		PlanPath:    *planFlag,
		ConfigPath:  *configFlag,
		OutDir:      *outFlag,
		ToolVersion: cliToolVersion(),
	})
	return emitExtensionResult(res)
}

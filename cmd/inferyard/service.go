package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"

	"inferyard/internal/platforms"
)

func runService(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("service", "expected subcommand: discover")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard service <discover> [options]")
		return exitOK
	}
	switch args[0] {
	case "discover":
		return runServiceDiscover(args[1:])
	default:
		return emitArgumentError("service", "unknown subcommand: "+args[0])
	}
}

func runServiceDiscover(args []string) int {
	fs := flag.NewFlagSet("service discover", flag.ContinueOnError)
	if code, ok := parseFlagSet(fs, "service discover", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("service discover", "unexpected positional arguments")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	exec, err := platforms.DiscoverServices(ctx)
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) ||
		(exec != nil && exec.ExitCode == exitInterrupted) {
		_, _ = fmt.Fprintln(os.Stderr, "cancelled")
		return emitResult(exitInterrupted, commandResult{
			Command:      "service discover",
			Status:       "interrupted",
			Completeness: "incomplete",
			Limitations:  []string{"cancelled"},
		})
	}
	if err != nil || exec == nil {
		return emitResult(exitError, commandResult{
			Command:      "service discover",
			Status:       "error",
			Completeness: "incomplete",
			Limitations:  []string{"service_discovery_error"},
			Details: map[string]any{
				"services":            []any{},
				"model_requests_sent": 0,
			},
		})
	}
	return emitResult(exec.ExitCode, commandResult{
		Command:      "service discover",
		Status:       exec.Status,
		Completeness: exec.Completeness,
		Limitations:  exec.Limitations,
		Details:      exec.Details,
	})
}

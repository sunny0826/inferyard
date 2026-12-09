package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"inferyard/studio/internal/remotenode"
)

var newAutostartManager = remotenode.NewAutostartManager

func runNodeAutostart(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printAutostartUsage(stderr)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		printAutostartUsage(stdout)
		return 0
	case "install":
		return runNodeAutostartInstall(args[1:], stdout, stderr)
	case "uninstall":
		return runNodeAutostartUninstall(args[1:], stdout, stderr)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown autostart action: %s\n", args[0])
		printAutostartUsage(stderr)
		return 2
	}
}

func printAutostartUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "usage:")
	_, _ = fmt.Fprintln(w, "  inferyardd node autostart install [--state-dir DIR] [--json]")
	_, _ = fmt.Fprintln(w, "  inferyardd node autostart uninstall [--state-dir DIR] [--json]")
}

type autostartCmdFlags struct {
	stateDir   string
	jsonOutput bool
}

func parseAutostartCmdFlags(name string, args []string, stderr io.Writer) (autostartCmdFlags, int, bool) {
	var cfg autostartCmdFlags
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&cfg.stateDir, "state-dir", "", "node credential and runtime state directory")
	fs.BoolVar(&cfg.jsonOutput, "json", false, "output result as JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return cfg, 0, false
		}
		return cfg, 2, false
	}
	if fs.NArg() > 0 {
		_, _ = fmt.Fprintf(stderr, "unexpected arguments: %v\n", fs.Args())
		return cfg, 2, false
	}
	return cfg, 0, true
}

func runNodeAutostartInstall(args []string, stdout, stderr io.Writer) int {
	cfg, exitCode, ok := parseAutostartCmdFlags("node autostart install", args, stderr)
	if !ok {
		return exitCode
	}
	resolvedStateDir, err := remotenode.ResolveStateDir(cfg.stateDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "resolve state dir: %v\n", err)
		return 2
	}
	exe, err := os.Executable()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "resolve inferyardd executable: %v\n", err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mgr := newAutostartManager(resolvedStateDir)
	cmd := []string{filepath.Clean(exe), "node", "connect", "--state-dir", resolvedStateDir}
	res, err := mgr.Install(ctx, remotenode.AutostartInstallOptions{Activate: true, Command: cmd})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "install autostart: %v\n", err)
		return 1
	}
	if err := remotenode.WriteAutostartMarker(resolvedStateDir, res); err != nil {
		_, _ = fmt.Fprintf(stderr, "write autostart marker: %v\n", err)
		return 1
	}
	if cfg.jsonOutput {
		if err := writeJSON(stdout, res); err != nil {
			_, _ = fmt.Fprintf(stderr, "encode autostart result: %v\n", err)
			return 1
		}
		return 0
	}
	_, _ = fmt.Fprintf(stdout, "Installed autostart (%s)\n", res.Mode)
	return 0
}

func runNodeAutostartUninstall(args []string, stdout, stderr io.Writer) int {
	cfg, exitCode, ok := parseAutostartCmdFlags("node autostart uninstall", args, stderr)
	if !ok {
		return exitCode
	}
	resolvedStateDir, err := remotenode.ResolveStateDir(cfg.stateDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "resolve state dir: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mgr := newAutostartManager(resolvedStateDir)
	res, err := mgr.Uninstall(ctx, true)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "uninstall autostart: %v\n", err)
		return 1
	}
	if cfg.jsonOutput {
		if err := writeJSON(stdout, res); err != nil {
			_, _ = fmt.Fprintf(stderr, "encode autostart result: %v\n", err)
			return 1
		}
		return 0
	}
	_, _ = fmt.Fprintln(stdout, "Uninstalled autostart")
	return 0
}

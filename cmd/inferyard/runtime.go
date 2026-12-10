package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"inferyard/internal/provisioning"
)

func runRuntime(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("runtime", "expected subcommand: prepare")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard runtime <prepare> [options]")
		return exitOK
	}
	switch args[0] {
	case "prepare":
		return runRuntimePrepare(args[1:])
	default:
		return emitArgumentError("runtime", "unknown subcommand: "+args[0])
	}
}

func runRuntimePrepare(args []string) int {
	fs := flag.NewFlagSet("runtime prepare", flag.ContinueOnError)
	profileFlag := fs.String("profile", "", "pinned Windows runtime profile name (required)")
	archiveFlag := fs.String("archive", "", "local pinned engine archive path (required)")
	runtimeArchiveFlag := fs.String("runtime-archive", "", "optional local pinned companion runtime archive path")
	outFlag := fs.String("out", "", "new output directory path (required)")
	if code, ok := parseFlagSet(fs, "runtime prepare", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("runtime prepare", "unexpected positional arguments")
	}
	if !flagWasSet(fs, "profile") {
		return emitArgumentError("runtime prepare", "--profile is required")
	}
	if !flagWasSet(fs, "archive") {
		return emitArgumentError("runtime prepare", "--archive is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("runtime prepare", "--out is required")
	}
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	absArchive, err := preserveLinkPath(*archiveFlag)
	if err != nil {
		return emitProvisioningIOError("runtime prepare", cfg)
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("runtime prepare", cfg)
	}
	absRuntimeArchive := ""
	if flagWasSet(fs, "runtime-archive") {
		absRuntimeArchive, err = preserveLinkPath(*runtimeArchiveFlag)
		if err != nil {
			return emitProvisioningIOError("runtime prepare", cfg)
		}
	}
	return runProvisioned("runtime prepare", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.PrepareRuntime(ctx, provisioning.RuntimePrepareOptions{
			Profile:        *profileFlag,
			Archive:        absArchive,
			RuntimeArchive: absRuntimeArchive,
			OutDir:         absOut,
		})
	})
}

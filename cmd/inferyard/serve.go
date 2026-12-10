package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"inferyard/internal/preparation"
)

func runServe(args []string) int {
	if len(args) == 0 {
		return emitArgumentError("serve", "expected subcommand: prepare")
	}
	if isHelpArg(args[0]) {
		_, _ = fmt.Fprintln(os.Stdout, "usage: inferyard serve <prepare> [options]")
		return exitOK
	}
	switch args[0] {
	case "prepare":
		return runServePrepare(args[1:])
	default:
		return emitArgumentError("serve", "unknown subcommand: "+args[0])
	}
}

func resolveEngineSourceFlags(
	fs *flag.FlagSet, cmd string, engineVal, receiptVal, installVal string, cfg provisionedRunConfig,
) (enginePath, receiptPath, installPath string, exitCode int, ok bool) {
	hasEngine := flagWasSet(fs, "engine")
	hasReceipt := flagWasSet(fs, "runtime-receipt")
	hasInstall := flagWasSet(fs, "installation")
	setCount := 0
	if hasEngine {
		setCount++
	}
	if hasReceipt {
		setCount++
	}
	if hasInstall {
		setCount++
	}
	if setCount == 0 {
		return "", "", "", emitArgumentError(cmd, "one of the arguments --engine --runtime-receipt --installation is required"), false
	}
	if setCount > 1 {
		return "", "", "", emitArgumentError(cmd, "arguments --engine, --runtime-receipt, and --installation are mutually exclusive"), false
	}
	var err error
	if hasEngine {
		if enginePath, err = preserveLinkPath(engineVal); err != nil {
			return "", "", "", emitProvisioningIOError(cmd, cfg), false
		}
	}
	if hasReceipt {
		if receiptPath, err = preserveLinkPath(receiptVal); err != nil {
			return "", "", "", emitProvisioningIOError(cmd, cfg), false
		}
	}
	if hasInstall {
		if installPath, err = preserveLinkPath(installVal); err != nil {
			return "", "", "", emitProvisioningIOError(cmd, cfg), false
		}
	}
	return enginePath, receiptPath, installPath, exitOK, true
}

func runServePrepare(args []string) int {
	fs := flag.NewFlagSet("serve prepare", flag.ContinueOnError)
	modelFlag := fs.String("model", "", "local model file or directory path (required)")
	engineFlag := fs.String("engine", "", "local llama-server or ninfer executable path")
	receiptFlag := fs.String("runtime-receipt", "", "prepared Windows runtime receipt path")
	installFlag := fs.String("installation", "", "local-engine-installation.v1 JSON or directory path")
	contextFlag := fs.Int("context-size", 0, "requested context window size (required)")
	portFlag := fs.Int("port", preparation.DefaultServePort, "loopback TCP port (default: 48857)")
	outFlag := fs.String("out", "", "output directory for serve-plan.json (required)")
	jsonFlag := fs.Bool("json", false, "emit JSON result (default)")
	if code, ok := parseFlagSet(fs, "serve prepare", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("serve prepare", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "serve prepare", boolFlagCheck{"json", jsonFlag}); !ok {
		return code
	}
	if !flagWasSet(fs, "model") {
		return emitArgumentError("serve prepare", "--model is required")
	}
	if !flagWasSet(fs, "context-size") {
		return emitArgumentError("serve prepare", "--context-size is required")
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("serve prepare", "--out is required")
	}
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	enginePath, receiptPath, installPath, code, ok := resolveEngineSourceFlags(
		fs, "serve prepare", *engineFlag, *receiptFlag, *installFlag, cfg,
	)
	if !ok {
		return code
	}
	if *contextFlag <= 0 {
		return emitArgumentError("serve prepare", "--context-size must be positive")
	}
	if *portFlag < 1 || *portFlag > 65535 {
		return emitArgumentError("serve prepare", "invalid port")
	}
	absModel, err := preserveLinkPath(*modelFlag)
	if err != nil {
		return emitProvisioningIOError("serve prepare", cfg)
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("serve prepare", cfg)
	}
	port := *portFlag
	opts := preparation.ServePrepareOptions{
		ModelPath:          absModel,
		ContextSize:        *contextFlag,
		Port:               &port,
		OutDir:             absOut,
		InstallationPath:   installPath,
		EnginePath:         enginePath,
		RuntimeReceiptPath: receiptPath,
	}
	return runProvisioned("serve prepare", cfg, func(ctx context.Context) (map[string]any, error) {
		return preparation.PrepareServePlan(ctx, opts)
	})
}

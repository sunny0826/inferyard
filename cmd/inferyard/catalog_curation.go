package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"inferyard/internal/catalog"
	"inferyard/internal/provisioning"
)

func runCatalogPlanMatrix(args []string) int {
	const cmd = "catalog plan-matrix"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	nodeFlag := fs.String("node", "", "node identifier override")
	hardwareJSONFlag := fs.String("hardware-json", "", "hardware snapshot JSON path")
	assetsJSONFlag := fs.String("assets-json", "", "assets scan JSON path")
	suiteFlag := fs.String("suite", "zh-core", "benchmark suite")
	reasoningModeFlag := fs.String("reasoning-mode", "on", "reasoning mode: off | on")
	outFlag := fs.String("out", "", "optional output matrix plan JSON path")
	modelsDirFlag := fs.String("models-dir", "", "models directory override")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if *reasoningModeFlag != "off" && *reasoningModeFlag != "on" {
		return emitArgumentError(cmd, fmt.Sprintf("invalid --reasoning-mode %q: choose from 'off', 'on'", *reasoningModeFlag))
	}

	var (
		modelsDir, hardwareJSON, assetsJSON, outPath string
		err                                          error
	)
	if flagWasSet(fs, "models-dir") {
		if modelsDir, err = resolveExecPath(*modelsDirFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}
	if flagWasSet(fs, "hardware-json") {
		if hardwareJSON, err = resolveExecPath(*hardwareJSONFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}
	if flagWasSet(fs, "assets-json") {
		if assetsJSON, err = resolveExecPath(*assetsJSONFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}
	if flagWasSet(fs, "out") {
		if outPath, err = resolveExecPath(*outFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}

	bundle, status, err := catalog.PlanPendingMatrixCommand(catalog.PlanMatrixCommandOptions{
		ModelsDir:       modelsDir,
		HardwareJSON:    hardwareJSON,
		AssetsJSON:      assetsJSON,
		Node:            *nodeFlag,
		Suite:           *suiteFlag,
		ReasoningMode:   *reasoningModeFlag,
		ExpectedVersion: cliToolVersion(),
		OutPath:         outPath,
	})
	if err != nil {
		return handleExecutionError(cmd, err)
	}
	return emitOK(cmd, status, bundle)
}

func runCatalogImportEvidence(args []string) int {
	const cmd = "catalog import-evidence"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	reportFlag := fs.String("report", "", "matrix-summary.json or studio.json path (required)")
	artifactIDFlag := fs.String("artifact-id", "", "optional artifact_id override")
	modelsDirFlag := fs.String("models-dir", "", "models directory override")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if !flagWasSet(fs, "report") {
		return emitArgumentError(cmd, "--report is required")
	}

	reportPath, err := resolveExecPath(*reportFlag)
	if err != nil {
		return emitExecIOError(cmd)
	}
	modelsDir := ""
	if flagWasSet(fs, "models-dir") {
		if modelsDir, err = resolveExecPath(*modelsDirFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}

	res, err := catalog.ImportEvidence(reportPath, catalog.ImportEvidenceOptions{
		ModelsDir:  modelsDir,
		ArtifactID: *artifactIDFlag,
	})
	if err != nil {
		return handleExecutionError(cmd, err)
	}
	if len(res.Imported) == 0 {
		return emitResult(exitBlocked, commandResult{
			Command:      cmd,
			Status:       "rejected",
			Completeness: "incomplete",
			Limitations:  []string{},
			Details:      res,
		})
	}
	return emitOK(cmd, "imported", res)
}

func runCatalogAdd(args []string) int {
	const cmd = "catalog add"
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	sourceFlag := fs.String("source", "", "HuggingFace or ModelScope model URL (required)")
	mirrorSourceFlag := fs.String("mirror-source", "", "optional complementary HuggingFace/ModelScope mirror URL")
	noMirrorProbeFlag := fs.Bool("no-mirror-probe", false, "skip automatic ModelScope mirror probing")
	modelFlag := fs.String("model", "", "model family ID (required)")
	artifactIDFlag := fs.String("artifact-id", "", "optional artifact_id override")
	titleFlag := fs.String("title", "", "optional display title")
	engineFlag := fs.String("engine", "llama-cpp", "target engine family (default: llama-cpp)")
	quantizationFlag := fs.String("quantization", "", "quantization label")
	summaryENFlag := fs.String("summary-en", "", "English summary")
	summaryZHFlag := fs.String("summary-zh", "", "Chinese summary")
	tokenEnvFlag := fs.String("token-env", "", "environment variable name holding optional auth token")
	proxyOriginFlag := fs.String("proxy-origin", "", "optional HTTP proxy origin")
	modelsDirFlag := fs.String("models-dir", "", "models directory override")
	if code, ok := parseFlagSet(fs, cmd, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError(cmd, "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, cmd, boolFlagCheck{"no-mirror-probe", noMirrorProbeFlag}); !ok {
		return code
	}
	if !flagWasSet(fs, "source") || !flagWasSet(fs, "model") {
		return emitArgumentError(cmd, "--source and --model are required")
	}

	modelsDir := ""
	if flagWasSet(fs, "models-dir") {
		var err error
		if modelsDir, err = resolveExecPath(*modelsDirFlag); err != nil {
			return emitExecIOError(cmd)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := provisionedRunConfig{
		label:         "catalog add failed",
		successStatus: "added",
		includeCause:  true,
	}
	res, err := catalog.AddCatalogEntry(ctx, *sourceFlag, *modelFlag, modelsDir, catalog.CatalogAddOptions{
		ArtifactID:      *artifactIDFlag,
		Title:           *titleFlag,
		Engine:          *engineFlag,
		Quantization:    *quantizationFlag,
		SummaryEN:       *summaryENFlag,
		SummaryZH:       *summaryZHFlag,
		TokenEnv:        *tokenEnvFlag,
		ProxyOrigin:     *proxyOriginFlag,
		MirrorSourceURL: *mirrorSourceFlag,
		NoMirrorProbe:   *noMirrorProbeFlag,
	})
	if err != nil {
		var det catalog.PreparationErrorDetailer
		if errors.As(err, &det) {
			err = provisioning.NewPrepError(det.PreparationReason(), det.PreparationCode(), det.PreparationDetails())
		}
		return handleProvisioningError(cmd, cfg, ctx, err)
	}
	return emitOK(cmd, "added", res)
}

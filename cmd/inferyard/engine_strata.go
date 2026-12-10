package main

import (
	"context"
	"flag"

	"inferyard/internal/provisioning"
)

func runEnginePrepareStrata(args []string) int {
	fs := flag.NewFlagSet("engine prepare-strata", flag.ContinueOnError)
	outFlag := fs.String("out", "", "Strata installation output directory path (required)")
	dataDirFlag := fs.String("data-dir", "", "optional Strata data directory")
	terminalFlag := fs.String("terminal", "", "Strata Terminal archive URL or local path")
	shaFlag := fs.String("expected-sha256", "", "optional lowercase 64-hex SHA-256 digest")
	feedFlag := fs.String("feed", "", "signed Strata release feed folder URL")
	releaseVerFlag := fs.String("release-version", "", "Strata release tag the Terminal belongs to")
	skipEngineFlag := fs.Bool("skip-engine", false, "install only the Terminal without the q4_lite engine component")
	proxyFlag := fs.String("proxy-origin", "", "explicit http(s) proxy origin (scheme://host[:port])")
	resumeFlag := fs.Bool("resume", false, "reuse an extracted Terminal that matches the expected checksum")
	progressFlag := fs.Bool("progress-stream", false, "emit single-line JSON transfer progress events on stderr")
	timeoutFlag := fs.Float64("timeout-seconds", 3600, "positive finite timeout in seconds (default: 3600)")
	if code, ok := parseFlagSet(fs, "engine prepare-strata", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine prepare-strata", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "engine prepare-strata",
		boolFlagCheck{"skip-engine", skipEngineFlag},
		boolFlagCheck{"resume", resumeFlag},
		boolFlagCheck{"progress-stream", progressFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("engine prepare-strata", "--out is required")
	}
	cfg := provisionedRunConfig{
		label: "Strata preparation failed", successStatus: "prepared",
		includeCause: true, dedupeCause: true,
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("engine prepare-strata", cfg)
	}
	opts := provisioning.StrataPrepareOptions{
		OutDir:         absOut,
		TerminalSource: *terminalFlag,
		ExpectedSHA256: explicitFlagString(fs, "expected-sha256", *shaFlag),
		FeedURL:        *feedFlag,
		ReleaseVersion: *releaseVerFlag,
		SkipEngine:     *skipEngineFlag,
		Resume:         *resumeFlag,
		ProxyOrigin:    explicitFlagString(fs, "proxy-origin", *proxyFlag),
		Timeout:        parseTransferTimeout(*timeoutFlag),
		Emitter:        progressEmitterIfEnabled(*progressFlag),
	}
	if flagWasSet(fs, "data-dir") {
		if opts.DataDir, err = preserveLinkPath(*dataDirFlag); err != nil {
			return emitProvisioningIOError("engine prepare-strata", cfg)
		}
	}
	return runProvisioned("engine prepare-strata", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.PrepareStrata(ctx, opts)
	})
}

func runEnginePreparePolystrata(args []string) int {
	fs := flag.NewFlagSet("engine prepare-polystrata", flag.ContinueOnError)
	outFlag := fs.String("out", "", "PolyStrata installation output directory path (required)")
	familyFlag := fs.String("family", "", "optional PolyStrata model family")
	dataDirFlag := fs.String("data-dir", "", "optional PolyStrata data directory")
	modelFlag := fs.String("model", "", "optional PolyStrata model size")
	contextFlag := fs.Int("context", 0, "optional context length")
	backendFlag := fs.String("backend", "", "optional backend: auto | cuda | hip | metal")
	modelSourceFlag := fs.String("model-source", "", "optional model source: auto | huggingface | modelscope")
	ggufFlag := fs.String("gguf-path", "", "optional local GGUF file path")
	pythonFlag := fs.String("python", "", "explicit Python 3.10-3.13 executable for PolyStrata .venv")
	sourceFlag := fs.String("source", "", "optional PolyStrata runtime archive URL or local path")
	shaFlag := fs.String("expected-sha256", "", "optional lowercase 64-hex SHA-256 digest")
	engineOnlyFlag := fs.Bool("engine-only", false, "install or upgrade only PolyStrata runtime, .venv, and prebuilt strata-poly")
	prebuiltFlag := fs.String("prebuilt-source", "", "prebuilt strata-poly archive URL or local path for --engine-only")
	prebuiltSHAFlag := fs.String("prebuilt-expected-sha256", "", "optional SHA-256 digest for --prebuilt-source")
	proxyFlag := fs.String("proxy-origin", "", "explicit http(s) proxy origin (scheme://host[:port])")
	resumeFlag := fs.Bool("resume", false, "resume an incomplete PolyStrata setup or runtime download when present")
	progressFlag := fs.Bool("progress-stream", false, "emit single-line JSON transfer progress events on stderr")
	timeoutFlag := fs.Float64("timeout-seconds", 3600, "positive finite timeout in seconds (default: 3600)")
	if code, ok := parseFlagSet(fs, "engine prepare-polystrata", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("engine prepare-polystrata", "unexpected positional arguments")
	}
	if code, ok := rejectExplicitFalseFlags(fs, "engine prepare-polystrata",
		boolFlagCheck{"engine-only", engineOnlyFlag},
		boolFlagCheck{"resume", resumeFlag},
		boolFlagCheck{"progress-stream", progressFlag},
	); !ok {
		return code
	}
	if !flagWasSet(fs, "out") {
		return emitArgumentError("engine prepare-polystrata", "--out is required")
	}
	if flagWasSet(fs, "backend") && !validPolystrataBackends[*backendFlag] {
		return emitArgumentError("engine prepare-polystrata", "invalid --backend: "+*backendFlag)
	}
	if flagWasSet(fs, "model-source") && !validPolystrataModelSources[*modelSourceFlag] {
		return emitArgumentError("engine prepare-polystrata", "invalid --model-source: "+*modelSourceFlag)
	}
	cfg := provisionedRunConfig{
		label: "PolyStrata preparation failed", successStatus: "prepared",
		includeCause: true, dedupeCause: true,
	}
	absOut, err := preserveLinkPath(*outFlag)
	if err != nil {
		return emitProvisioningIOError("engine prepare-polystrata", cfg)
	}
	opts := provisioning.PolystrataPrepareOptions{
		OutDir:                 absOut,
		Family:                 *familyFlag,
		ModelSize:              *modelFlag,
		Backend:                *backendFlag,
		ModelSource:            *modelSourceFlag,
		Source:                 *sourceFlag,
		ExpectedSHA256:         explicitFlagString(fs, "expected-sha256", *shaFlag),
		Python:                 *pythonFlag,
		EngineOnly:             *engineOnlyFlag,
		Resume:                 *resumeFlag,
		PrebuiltSource:         *prebuiltFlag,
		PrebuiltExpectedSHA256: explicitFlagString(fs, "prebuilt-expected-sha256", *prebuiltSHAFlag),
		ProxyOrigin:            explicitFlagString(fs, "proxy-origin", *proxyFlag),
		Timeout:                parseTransferTimeout(*timeoutFlag),
		Emitter:                progressEmitterIfEnabled(*progressFlag),
	}
	if flagWasSet(fs, "data-dir") {
		if opts.DataDir, err = preserveLinkPath(*dataDirFlag); err != nil {
			return emitProvisioningIOError("engine prepare-polystrata", cfg)
		}
	}
	if flagWasSet(fs, "context") {
		v := *contextFlag
		opts.ContextSize = &v
	}
	if flagWasSet(fs, "gguf-path") {
		if opts.GGUFPath, err = preserveLinkPath(*ggufFlag); err != nil {
			return emitProvisioningIOError("engine prepare-polystrata", cfg)
		}
	}
	return runProvisioned("engine prepare-polystrata", cfg, func(ctx context.Context) (map[string]any, error) {
		return provisioning.PreparePolystrata(ctx, opts)
	})
}

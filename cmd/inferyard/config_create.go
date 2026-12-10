package main

import (
	"context"
	"flag"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"inferyard/internal/evidence"
	"inferyard/internal/preparation"
)

type configCreateFlags struct {
	profile        string
	contextSize    int
	workspace      string
	preflight      string
	bundles        stringSliceFlag
	results        string
	engine         string
	runtimeReceipt string
	installation   string
	model          string
	servedModel    string
	maxTokens      int
	timeoutSeconds float64
	promptCache    string
	reasoningMode  string
	servicePID     int
	outs           stringSliceFlag
	port           int
	modelRepo      string
	modelRevision  string
	modelSource    string
}

func runConfigCreate(args []string) int {
	fs := flag.NewFlagSet("config create", flag.ContinueOnError)
	var f configCreateFlags
	fs.StringVar(&f.profile, "profile", "", "optional benchmark profile: context-speed")
	fs.IntVar(&f.contextSize, "context-size", 0, "optional context window size")
	fs.StringVar(&f.workspace, "workspace", "", "optional starter workspace directory")
	fs.StringVar(&f.preflight, "preflight", "", "optional device-preflight.json path")
	fs.Var(&f.bundles, "bundle", "bundle JSON path or registered name (repeatable with matching --out)")
	fs.StringVar(&f.results, "results", "", "results root directory path")
	fs.StringVar(&f.engine, "engine", "", "local llama-server executable path")
	fs.StringVar(&f.runtimeReceipt, "runtime-receipt", "", "prepared Windows runtime receipt path")
	fs.StringVar(&f.installation, "installation", "", "local-engine-installation.v1 JSON or directory path")
	fs.StringVar(&f.model, "model", "", "local model file or directory path")
	fs.StringVar(&f.servedModel, "served-model", "", "optional served model alias")
	fs.IntVar(&f.maxTokens, "max-tokens", 0, "optional generation max_tokens override")
	fs.Float64Var(&f.timeoutSeconds, "timeout-seconds", 0, "optional per-request timeout in seconds")
	fs.StringVar(&f.promptCache, "prompt-cache", "", "llama.cpp only: disabled")
	fs.StringVar(&f.reasoningMode, "reasoning-mode", "", "freeze thinking mode: off | on")
	fs.IntVar(&f.servicePID, "service-pid", 0, "optional running managed service PID to adopt")
	fs.Var(&f.outs, "out", "candidate output directory (repeatable, one per --bundle)")
	fs.IntVar(&f.port, "port", preparation.DefaultServePort, "loopback TCP port (default: 48857)")
	fs.StringVar(&f.modelRepo, "model-repo", "", "repository declaration (default: local, or source record)")
	fs.StringVar(&f.modelRevision, "model-revision", "", "model revision declaration")
	fs.StringVar(&f.modelSource, "model-source", "", "explicit source.json; checked against the selected local file")
	if code, ok := parseFlagSet(fs, "config create", args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		return emitArgumentError("config create", "unexpected positional arguments")
	}
	if len(f.bundles) == 0 {
		return emitArgumentError("config create", "--bundle is required")
	}
	if len(f.outs) == 0 {
		return emitArgumentError("config create", "--out is required")
	}
	cfg := provisionedRunConfig{label: "preparation failed", successStatus: "prepared"}
	enginePath, receiptPath, installPath, code, ok := resolveEngineSourceFlags(
		fs, "config create", f.engine, f.runtimeReceipt, f.installation, cfg,
	)
	if !ok {
		return code
	}
	if code, ok := validateConfigCreateArgs(fs, &f); !ok {
		return code
	}
	opts, code, ok := buildConfigCreateOptions(fs, &f, enginePath, receiptPath, installPath, cfg)
	if !ok {
		return code
	}
	return runProvisioned("config create", cfg, func(ctx context.Context) (map[string]any, error) {
		return preparation.CreateCandidate(ctx, opts)
	})
}

func validateConfigCreateArgs(fs *flag.FlagSet, f *configCreateFlags) (int, bool) {
	const cmd = "config create"
	hasProfile := flagWasSet(fs, "profile")
	hasContextSize := flagWasSet(fs, "context-size")
	hasWorkspace := flagWasSet(fs, "workspace")
	hasPreflight := flagWasSet(fs, "preflight")
	hasResults := flagWasSet(fs, "results")
	hasInstall := flagWasSet(fs, "installation")
	hasModel := flagWasSet(fs, "model")
	hasServedModel := flagWasSet(fs, "served-model")
	hasMaxTokens := flagWasSet(fs, "max-tokens")
	hasTimeout := flagWasSet(fs, "timeout-seconds")
	hasPromptCache := flagWasSet(fs, "prompt-cache")
	hasReasoning := flagWasSet(fs, "reasoning-mode")
	hasServicePID := flagWasSet(fs, "service-pid")
	hasModelRepo := flagWasSet(fs, "model-repo")
	hasModelRevision := flagWasSet(fs, "model-revision")
	hasModelSource := flagWasSet(fs, "model-source")

	if hasProfile && f.profile != "context-speed" {
		return emitArgumentError(cmd, "invalid --profile: "+f.profile), false
	}
	if hasPromptCache && f.promptCache != "disabled" {
		return emitArgumentError(cmd, "invalid --prompt-cache: "+f.promptCache), false
	}
	if hasReasoning && f.reasoningMode != "off" && f.reasoningMode != "on" {
		return emitArgumentError(cmd, "invalid --reasoning-mode: "+f.reasoningMode), false
	}
	if len(f.bundles) == 0 || len(f.bundles) != len(f.outs) {
		return emitArgumentError(cmd, "each --bundle requires a matching --out"), false
	}
	isSpeed := hasProfile && f.profile == "context-speed"
	if isSpeed && hasReasoning && f.reasoningMode == "on" {
		return emitArgumentError(cmd, "context-speed profile requires reasoning off"), false
	}
	isLegacyWS := hasPreflight || hasWorkspace
	local := hasInstall || (!isSpeed && !isLegacyWS && hasModel)
	if local {
		if !hasModel || !hasResults {
			return emitArgumentError(cmd, "--installation requires --model and --results"), false
		}
		if hasProfile || hasPreflight || hasModelSource {
			return emitArgumentError(cmd, "local installations do not accept --profile, --preflight or --model-source"), false
		}
		if hasContextSize && (f.contextSize < 1 || f.contextSize > 524288) {
			return emitArgumentError(cmd, "--context-size must be in 1..524288"), false
		}
		if hasMaxTokens && (f.maxTokens < 1 || f.maxTokens > 32768) {
			return emitArgumentError(cmd, "--max-tokens must be in 1..32768"), false
		}
		if hasTimeout && (math.IsNaN(f.timeoutSeconds) || math.IsInf(f.timeoutSeconds, 0) || f.timeoutSeconds <= 0) {
			return emitArgumentError(cmd, "--timeout-seconds must be positive and finite"), false
		}
		if hasServicePID && f.servicePID <= 0 {
			return emitArgumentError(cmd, "--service-pid must be positive"), false
		}
	} else {
		if len(f.bundles) != 1 {
			return emitArgumentError(cmd, "multiple --bundle targets require --model and --results"), false
		}
		if hasServedModel || hasMaxTokens || hasTimeout || hasServicePID || (!isSpeed && hasModel) {
			return emitArgumentError(cmd, "local model options require --installation"), false
		}
		if hasProfile != (hasContextSize && f.contextSize != 0) {
			return emitArgumentError(cmd, "--profile and --context-size must be provided together"), false
		}
		if hasContextSize && f.contextSize != 65536 && f.contextSize != 131072 && f.contextSize != 262144 {
			return emitArgumentError(cmd, "unsupported context-speed context size"), false
		}
		if !hasWorkspace {
			hasSource := hasPreflight || (isSpeed && hasModel)
			if !hasSource || !hasResults {
				return emitArgumentError(cmd, "--preflight and --results are required without --workspace"), false
			}
		}
	}
	if f.port < 1 || f.port > 65535 {
		return emitArgumentError(cmd, "invalid port"), false
	}
	if (hasModelRepo && strings.TrimSpace(f.modelRepo) == "") ||
		(hasModelRevision && strings.TrimSpace(f.modelRevision) == "") {
		return emitArgumentError(cmd, "model declaration must be nonempty"), false
	}
	return exitOK, true
}

func buildConfigCreateOptions(
	fs *flag.FlagSet, f *configCreateFlags, enginePath, receiptPath, installPath string, cfg provisionedRunConfig,
) (preparation.CreateCandidateOptions, int, bool) {
	const cmd = "config create"
	port := f.port
	opts := preparation.CreateCandidateOptions{
		Engine:         enginePath,
		RuntimeReceipt: receiptPath,
		Installation:   installPath,
		Profile:        f.profile,
		Port:           &port,
	}
	var err error
	if flagWasSet(fs, "workspace") {
		if opts.Workspace, err = preserveLinkPath(f.workspace); err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	if flagWasSet(fs, "preflight") {
		if opts.Preflight, err = preserveLinkPath(f.preflight); err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	if flagWasSet(fs, "results") {
		if opts.Results, err = preserveLinkPath(f.results); err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	if flagWasSet(fs, "model") {
		if opts.Model, err = preserveLinkPath(f.model); err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	if flagWasSet(fs, "model-source") {
		if opts.ModelSourceRecord, err = preserveLinkPath(f.modelSource); err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	if flagWasSet(fs, "context-size") {
		v := f.contextSize
		opts.ContextSize = &v
	}
	if flagWasSet(fs, "max-tokens") {
		v := f.maxTokens
		opts.MaxTokens = &v
	}
	if flagWasSet(fs, "timeout-seconds") {
		v := f.timeoutSeconds
		opts.TimeoutSeconds = &v
	}
	if flagWasSet(fs, "service-pid") {
		v := f.servicePID
		opts.ServicePID = &v
	}
	if flagWasSet(fs, "served-model") {
		opts.ServedModel = f.servedModel
	}
	if flagWasSet(fs, "prompt-cache") {
		opts.PromptCache = f.promptCache
	}
	if flagWasSet(fs, "reasoning-mode") {
		opts.ReasoningMode = f.reasoningMode
	}
	if flagWasSet(fs, "model-repo") {
		opts.ModelRepo = f.modelRepo
	}
	if flagWasSet(fs, "model-revision") {
		opts.ModelRevision = f.modelRevision
	}
	absOuts, err := preserveLinkPaths([]string(f.outs))
	if err != nil {
		return opts, emitProvisioningIOError(cmd, cfg), false
	}
	normBundles := make([]string, len(f.bundles))
	for i, raw := range f.bundles {
		item := raw
		if opts.Workspace != "" {
			item = resolveWorkspaceBundle(opts.Workspace, item)
		}
		normBundles[i], err = normalizeBundleArg(item)
		if err != nil {
			return opts, emitProvisioningIOError(cmd, cfg), false
		}
	}
	opts.Bundles = normBundles
	opts.Outs = absOuts
	opts.Bundle = normBundles[0]
	opts.Out = absOuts[0]
	return opts, exitOK, true
}

func bareBundleName(raw string) (string, bool) {
	if raw == "" || filepath.IsAbs(raw) {
		return "", false
	}
	trimmed := raw
	for {
		if strings.HasPrefix(trimmed, "./") {
			trimmed = trimmed[2:]
		} else if runtime.GOOS == "windows" && strings.HasPrefix(trimmed, `.\`) {
			trimmed = trimmed[2:]
		} else {
			break
		}
	}
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", false
	}
	if strings.ContainsRune(trimmed, '/') || (runtime.GOOS == "windows" && strings.ContainsRune(trimmed, '\\')) {
		return "", false
	}
	if filepath.VolumeName(trimmed) != "" {
		return "", false
	}
	return trimmed, true
}

func hasBundleSuffix(name string) bool {
	idx := strings.LastIndexByte(name, '.')
	return idx > 0 && strings.Trim(name[:idx], ".") != ""
}

func resolveWorkspaceBundle(absWS, raw string) string {
	name, ok := bareBundleName(raw)
	if !ok {
		return raw
	}
	cand := evidence.JoinRaw(evidence.JoinRaw(absWS, "bundles"), name+".json")
	if !hasBundleSuffix(name) {
		return cand
	}
	if info, err := os.Stat(cand); err == nil && info.Mode().IsRegular() {
		return cand
	}
	return raw
}

func normalizeBundleArg(raw string) (string, error) {
	if name, ok := bareBundleName(raw); ok {
		if _, err := os.Stat(raw); err != nil {
			return name, nil
		}
	}
	return preserveLinkPath(raw)
}

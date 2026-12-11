package remotenode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/preparation"
	"inferyard/internal/provisioning"
)

type speedCandidateTargets struct {
	opsDir        string
	batchDir      string
	preflightJSON string
	candDir       string
	port          int
}

func prepareSpeedCandidateSync(
	ctx context.Context, spec contextSpeedSpec, opsDir, batchDir string,
) (string, int, error) {
	if _, err := provisioning.InitWorkspace(ctx, provisioning.InitWorkspaceOptions{
		OutDir:  opsDir,
		Bundles: []string{bundles.ContextSpeedBundleID},
	}); err != nil {
		return "", 0, err
	}
	preflightDir := filepath.Join(opsDir, "preflight", "selected")
	dcRes, err := platforms.InspectDevice(ctx, platforms.InspectDeviceOptions{
		ModelPath: spec.ModelPath,
		OutDir:    preflightDir,
	})
	if err != nil {
		return "", 0, err
	}
	if dcRes == nil || dcRes.ExitCode != 0 {
		if dcRes != nil && len(dcRes.Limitations) > 0 {
			return "", 0, errors.New(dcRes.Limitations[0])
		}
		return "", 0, errors.New("device_preflight_blocked")
	}
	preflightJSON := filepath.Join(preflightDir, "device-preflight.json")
	port, err := allocateServicePort(map[int]struct{}{}, false)
	if err != nil {
		return "", 0, err
	}
	candDir := filepath.Join(opsDir, "candidates", "selected")
	targets := speedCandidateTargets{
		opsDir:        opsDir,
		batchDir:      batchDir,
		preflightJSON: preflightJSON,
		candDir:       candDir,
		port:          port,
	}
	communityCand, engineBin, err := tryCreateCommunitySpeedCandidate(ctx, spec, targets)
	if err != nil {
		return "", 0, err
	}
	if communityCand != "" {
		return communityCand, port, nil
	}
	if engineBin == "" {
		return "", 0, errors.New("engine_binary_not_found")
	}
	cand, err := createFallbackPrismCandidate(ctx, fallbackPrismInputs{
		preflightJSON: preflightJSON,
		bundleJSON:    filepath.Join(opsDir, "bundles", bundles.ContextSpeedBundleID+".json"),
		resultsDir:    batchDir,
		candDir:       candDir,
		engineBin:     engineBin,
		contextSize:   spec.ContextSize,
		port:          port,
	})
	return cand, port, err
}

func tryCreateCommunitySpeedCandidate(
	ctx context.Context, spec contextSpeedSpec, targets speedCandidateTargets,
) (string, string, error) {
	engineBin, receipt, err := resolveSpeedBinaryOrReceipt(spec)
	if err != nil {
		return "", "", err
	}
	port := targets.port
	opts := preparation.CreateCandidateOptions{
		Workspace:   targets.opsDir,
		Bundle:      bundles.ContextSpeedBundleID,
		Bundles:     []string{bundles.ContextSpeedBundleID},
		Profile:     "context-speed",
		ContextSize: &spec.ContextSize,
		Preflight:   targets.preflightJSON,
		Results:     targets.batchDir,
		Port:        &port,
		Out:         targets.candDir,
		Outs:        []string{targets.candDir},
	}
	switch {
	case runtime.GOOS == "windows" && receipt != "":
		opts.RuntimeReceipt = receipt
	case runtime.GOOS == "darwin" && engineBin != "" && receipt == "":
		opts.Engine = engineBin
	default:
		return "", engineBin, nil
	}
	if _, err := preparation.CreateCandidate(ctx, opts); err != nil {
		if runtime.GOOS == "windows" && engineBin == "" {
			return "", "", err
		}
		return "", engineBin, nil
	}
	return filepath.Join(targets.candDir, "candidate.toml"), engineBin, nil
}

func resolveSpeedBinaryOrReceipt(spec contextSpeedSpec) (string, string, error) {
	if spec.RuntimeReceipt != "" {
		return "", spec.RuntimeReceipt, nil
	}
	eng := spec.EnginePath
	if filepath.Base(eng) == "runtime-receipt.json" && isPlainRegularFile(eng) {
		return "", eng, nil
	}
	if isExistingDir(eng) {
		rec := filepath.Join(eng, "runtime-receipt.json")
		if isPlainRegularFile(rec) {
			return "", rec, nil
		}
		bin := preparation.ResolveEngineDirBinary(eng)
		if bin == "" {
			return "", "", errors.New("engine_binary_not_found")
		}
		return bin, preparation.FindBinaryRuntimeReceipt(bin), nil
	}
	if info, err := os.Stat(eng); err == nil && !info.IsDir() {
		resolved, err := evidence.ResolvePathStrict(eng)
		if err != nil {
			return "", "", err
		}
		return resolved, preparation.FindBinaryRuntimeReceipt(resolved), nil
	}
	return "", "", errors.New("engine_binary_not_found")
}

func bindAndPlanSpeedSync(ctx context.Context, candidateTOML, opsDir string, ep jobServiceEndpoint) (string, error) {
	if ep.ServerPID == nil {
		return "", errors.New("candidate_bind_failed")
	}
	boundDir := filepath.Join(opsDir, "bound", "selected")
	if _, err := preparation.BindService(ctx, preparation.BindServiceOptions{
		CandidatePath: candidateTOML,
		PID:           *ep.ServerPID,
		Endpoint:      ep.URL,
		OutDir:        boundDir,
	}); err != nil {
		return "", err
	}
	boundTOML := filepath.Join(boundDir, "config.toml")
	planDir := filepath.Join(opsDir, "plans", "selected")
	if _, err := config.WriteContextSpeedPlan(config.ContextSpeedPlanOptions{
		ConfigPath: boundTOML,
		OutDir:     planDir,
	}); err != nil {
		return "", err
	}
	return filepath.Join(planDir, "plan.json"), nil
}

func countSealedSpeedTrials(batchDir string) int {
	entries, err := os.ReadDir(filepath.Join(batchDir, "runs"))
	if err != nil {
		return 0
	}
	count := 0
	for _, ent := range entries {
		if ent.IsDir() && isPlainRegularFile(filepath.Join(batchDir, "runs", ent.Name(), "manifest.json")) {
			count++
		}
	}
	return count
}

func readFallbackPreflightSelected(preflightJSON, system string) (map[string]any, error) {
	doc, err := readExistingJSONMap(preflightJSON)
	if err != nil || len(doc) == 0 {
		return nil, errors.New("device_preflight_blocked")
	}
	if details, ok := doc["details"].(map[string]any); ok {
		doc = details
	}
	hw, _ := doc["hardware"].(map[string]any)
	rec, _ := doc["recommendation"].(map[string]any)
	sel, _ := rec["selected"].(map[string]any)
	if stringField(hw, "platform") != system || stringField(rec, "status") != "recommended" || len(sel) == 0 {
		return nil, errors.New("device_preflight_blocked")
	}
	return sel, nil
}

func readFallbackGGUFTemplate(ctx context.Context, modelPath string) (map[string]any, []byte, error) {
	meta, err := config.ReadGGUFMetadataContext(
		ctx, modelPath, "general.architecture", "general.name", "general.file_type", "tokenizer.chat_template",
	)
	if err != nil {
		return nil, nil, err
	}
	arch := stringField(meta, "general.architecture")
	if arch != "" {
		if extra, eErr := config.ReadGGUFMetadataContext(ctx, modelPath, arch+".context_length"); eErr == nil {
			for k, v := range extra {
				meta[k] = v
			}
		}
	}
	tpl := stringField(meta, "tokenizer.chat_template")
	if strings.TrimSpace(tpl) == "" {
		return nil, nil, provisioning.NewPrepError("chat_template_unavailable", 2, nil)
	}
	return meta, []byte(tpl), nil
}

func collectFallbackEngineLibraries(ctx context.Context, engineBin, system string) (map[string]string, error) {
	dir := filepath.Dir(engineBin)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	pattern := "*.so*"
	if system == "Darwin" {
		pattern = "*.dylib"
	} else if system == "Windows" {
		pattern = "*.dll"
	}
	out := map[string]string{}
	if id, err := config.HashFile(ctx, engineBin, ""); err == nil {
		out[filepath.Base(engineBin)] = id.SHA256
	}
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		if matched, _ := filepath.Match(pattern, ent.Name()); !matched {
			continue
		}
		if id, err := config.HashFile(ctx, filepath.Join(dir, ent.Name()), ""); err == nil {
			out[ent.Name()] = id.SHA256
		}
	}
	return out, nil
}

func fallbackHostSystem() string {
	switch runtime.GOOS {
	case "darwin":
		return "Darwin"
	case "windows":
		return "Windows"
	default:
		return "Linux"
	}
}

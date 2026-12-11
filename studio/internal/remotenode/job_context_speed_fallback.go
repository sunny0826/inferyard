package remotenode

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/preparation"
)

type fallbackPrismInputs struct {
	preflightJSON string
	bundleJSON    string
	resultsDir    string
	candDir       string
	engineBin     string
	contextSize   int
	port          int
}

func createFallbackPrismCandidate(ctx context.Context, inp fallbackPrismInputs) (string, error) {
	system := fallbackHostSystem()
	selected, err := readFallbackPreflightSelected(inp.preflightJSON, system)
	if err != nil {
		return "", err
	}
	bundleDoc, err := readExistingJSONMap(inp.bundleJSON)
	if err != nil || len(bundleDoc) == 0 {
		return "", errors.New("invalid_input")
	}
	enginePath, err := evidence.ResolvePathStrict(inp.engineBin)
	if err != nil {
		return "", err
	}
	engineID, err := config.HashFile(ctx, enginePath, "")
	if err != nil {
		return "", err
	}
	modelPath, err := evidence.ResolvePathStrict(stringField(selected, "model_path"))
	if err != nil {
		return "", err
	}
	metadata, templateRaw, err := readFallbackGGUFTemplate(ctx, modelPath)
	if err != nil {
		return "", err
	}
	libMap, err := collectFallbackEngineLibraries(ctx, engineID.Path, system)
	if err != nil {
		return "", err
	}
	envSnap, _ := platforms.EnvironmentSnapshot(ctx, nil)
	cfg, err := buildFallbackPrismConfig(fallbackBuildInput{
		inp:         inp,
		system:      system,
		selected:    selected,
		bundleDoc:   bundleDoc,
		engineID:    engineID,
		modelPath:   modelPath,
		metadata:    metadata,
		templateRaw: templateRaw,
		envSnap:     envSnap,
	})
	if err != nil {
		return "", err
	}
	return writeFallbackPrismDir(ctx, inp, cfg, libMap, templateRaw)
}

type fallbackBuildInput struct {
	inp         fallbackPrismInputs
	system      string
	selected    map[string]any
	bundleDoc   map[string]any
	engineID    config.FileIdentity
	modelPath   string
	metadata    map[string]any
	templateRaw []byte
	envSnap     map[string]any
}

func resolveFallbackBackendAndNGL(selectedMode, enginePath, system string) (string, string) {
	mode := strings.TrimSpace(selectedMode)
	if mode != "metal" && mode != "cuda" {
		mode = "cpu"
	}
	if mode != "cpu" {
		if bundled := preparation.LlamaCppBundledBackends(enginePath, system); bundled != nil && !bundled[mode] {
			mode = "cpu"
		}
	}
	switch mode {
	case "metal":
		return "metal", "99"
	case "cuda":
		return "cuda", "999"
	default:
		return "cpu", "0"
	}
}

func buildFallbackPrismConfig(b fallbackBuildInput) (map[string]any, error) {
	manifestPath := filepath.Join(b.inp.candDir, "engine-sha256.json")
	templatePath := filepath.Join(b.inp.candDir, "chat-template.jinja")
	threads, _ := jsonNumberInt(b.selected["threads"])
	minMem, _ := jsonNumberInt(b.selected["min_available_memory_bytes"])
	minDisk, _ := jsonNumberInt(b.selected["min_disk_bytes"])
	mode, ngl := resolveFallbackBackendAndNGL(stringField(b.selected, "mode"), b.engineID.Path, b.system)
	displayName := stringField(b.metadata, "general.name")
	if displayName == "" {
		displayName = filePathStem(b.modelPath)
	}
	cfg := assembleFallbackConfigMap(fallbackConfigSpec{
		system:       b.system,
		inp:          b.inp,
		mode:         mode,
		ngl:          ngl,
		threads:      threads,
		minMem:       minMem,
		minDisk:      minDisk,
		displayName:  displayName,
		modelPath:    b.modelPath,
		engineID:     b.engineID,
		manifestPath: manifestPath,
		templatePath: templatePath,
		templateSHA:  evidence.SHA256Bytes(b.templateRaw),
		bundleVer:    stringField(b.bundleDoc, "version"),
		envSnap:      b.envSnap,
	})
	if err := applyFallbackSpeedRecipe(cfg, b.metadata, b.inp.contextSize); err != nil {
		return nil, err
	}
	if err := verifyFallbackSpeedExperiment(cfg, b.bundleDoc); err != nil {
		return nil, err
	}
	return cfg, nil
}

type fallbackConfigSpec struct {
	system       string
	inp          fallbackPrismInputs
	mode         string
	ngl          string
	threads      int
	minMem       int
	minDisk      int
	displayName  string
	modelPath    string
	engineID     config.FileIdentity
	manifestPath string
	templatePath string
	templateSHA  string
	bundleVer    string
	envSnap      map[string]any
}

func buildFallbackConditions(s fallbackConfigSpec) map[string]any {
	cond := map[string]any{
		"context_size":              int64(s.inp.contextSize),
		"threads":                   int64(s.threads),
		"threads_batch":             int64(s.threads),
		"slots":                     int64(1),
		"cache_policy":              "disabled",
		"ac_online":                 true,
		"profile":                   "unknown",
		"governor":                  "unknown",
		"epp":                       "unknown",
		"allow_unknown_environment": true,
		"model_loaded":              true,
		"background_load":           "macOS desktop; recheck actual load before freezing a trial",
	}
	if s.system == "Linux" {
		applyLinuxFallbackConditions(cond, s.envSnap)
		return cond
	}
	if s.envSnap != nil {
		for _, k := range []string{"profile", "macos_power_policy"} {
			if v, ok := s.envSnap[k]; ok && v != nil {
				cond[k] = v
			}
		}
	}
	return cond
}

func assembleFallbackConfigMap(s fallbackConfigSpec) map[string]any {
	defaults := config.ConfigDefaults()
	deviceID := "LAB-MACOS-001"
	if s.system == "Linux" {
		deviceID = "LAB-LINUX-001"
	} else if s.system == "Windows" {
		deviceID = "LAB-WINDOWS-001"
	}
	tel := cloneMapShallow(defaults["telemetry"])
	tel["service_rss_required"] = true
	outSec := cloneMapShallow(defaults["output"])
	outSec["root"] = resolvePathLikePython(s.inp.resultsDir)
	outSec["min_available_memory_bytes"] = int64(s.minMem)
	outSec["min_disk_bytes"] = int64(s.minDisk)
	startupArgs := []string{
		"-m", s.modelPath, "-ngl", s.ngl,
		"-t", strconv.Itoa(s.threads), "-tb", strconv.Itoa(s.threads),
		"-c", strconv.Itoa(s.inp.contextSize), "-np", "1",
		"--host", "127.0.0.1", "--port", strconv.Itoa(s.inp.port),
		"--reasoning", "off", "--jinja",
		"--chat-template-kwargs", `{"enable_thinking":false}`,
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "--slots",
	}
	return map[string]any{
		"schema_version": int64(evidence.SchemaVersion),
		"bundle":         map[string]any{"path": resolvePathLikePython(s.inp.bundleJSON), "version": s.bundleVer},
		"device":         map[string]any{"id": deviceID, "client_position": "same_host_native"},
		"endpoint":       map[string]any{"url": "http://127.0.0.1:" + strconv.Itoa(s.inp.port), "server_pid": int64(1), "process_start_ticks": int64(1)},
		"engine": map[string]any{
			"adapter":                  "prism_llama_server_v1",
			"release":                  engines.Release,
			"backend":                  s.mode,
			"binary_path":              s.engineID.Path,
			"binary_sha256":            s.engineID.SHA256,
			"runtime_library_manifest": s.manifestPath,
			"startup_args":             stringsToAnySlice(startupArgs),
		},
		"model": map[string]any{
			"display_name":    s.displayName,
			"repo":            "local",
			"revision":        "local",
			"local_path":      s.modelPath,
			"packing":         "GGUF",
			"template_path":   s.templatePath,
			"template_sha256": s.templateSHA,
		},
		"generation": config.ContextSpeedGeneration(),
		"conditions": buildFallbackConditions(s),
		"execution":  cloneMapShallow(defaults["execution"]),
		"telemetry":  tel,
		"evidence":   cloneMapShallow(defaults["evidence"]),
		"output":     outSec,
	}
}

func applyLinuxFallbackConditions(cond, envSnap map[string]any) {
	var hasAC bool
	acVal := true
	if envSnap != nil {
		if b, ok := envSnap["ac_online"].(bool); ok {
			hasAC, acVal = true, b
		}
	}
	cond["ac_online"] = acVal
	obsCount := 0
	for _, k := range []string{"profile", "governor"} {
		if v := strings.TrimSpace(stringField(envSnap, k)); v != "" {
			cond[k] = v
			obsCount++
		}
	}
	if !hasAC || obsCount != 2 {
		cond["environment_admission"] = map[string]any{
			"definition":      "environment-admission.v2",
			"required_fields": []any{},
		}
	}
	if epp := strings.TrimSpace(stringField(envSnap, "epp")); epp != "" {
		cond["epp"] = epp
		cond["require_epp_match"] = true
	} else {
		cond["epp"] = "unknown"
		cond["require_epp_match"] = false
	}
}

func applyFallbackSpeedRecipe(cfg, metadata map[string]any, reqCtx int) error {
	arch := stringField(metadata, "general.architecture")
	maxCtx, ok := jsonNumberInt(metadata[arch+".context_length"])
	if !ok || maxCtx <= 0 || maxCtx < reqCtx {
		return errors.New("model_context_unsupported")
	}
	cond := cfg["conditions"].(map[string]any)
	cond["context_size"] = int64(reqCtx)
	cond["slots"] = int64(1)
	cond["cache_policy"] = "disabled"
	cfg["generation"] = config.ContextSpeedGeneration()
	execSec := cfg["execution"].(map[string]any)
	execSec["repeats"] = int64(1)
	execSec["concurrency"] = int64(1)
	execSec["warmup_count"] = int64(0)
	execSec["order"] = "fixed"
	execSec["require_fresh_process"] = false
	eng := cfg["engine"].(map[string]any)
	args, _ := extractStringSlice(eng["startup_args"])
	ctxStr := strconv.Itoa(reqCtx)
	eng["startup_args"] = stringsToAnySlice(engines.ReplaceStartupArguments(args, map[string]string{"-c": ctxStr, "--ctx-size": ctxStr}))
	return nil
}

func verifyFallbackSpeedExperiment(cfg, bundle map[string]any) error {
	if err := config.ValidateRuntimeConfig(cfg); err != nil {
		return err
	}
	cond := cfg["conditions"].(map[string]any)
	ctxVal, ok := jsonNumberInt(cond["context_size"])
	caseID := config.ContextSpeedCases()[ctxVal]
	if !ok || caseID == "" {
		return errors.New("context_unsupported")
	}
	gen := cfg["generation"].(map[string]any)
	workload := map[string]any{
		"workload_id":          "context-speed",
		"purpose":              "performance",
		"repeats":              int64(5),
		"output_mode":          "strict_fixed_length",
		"protocol":             map[string]any{"kind": "fixed", "case_ids": []any{caseID}},
		"input_target_tokens":  nil,
		"output_budget_tokens": gen["max_tokens"],
	}
	_, err := config.ClassifyWorkloadInputs(workload, cfg, bundle, config.ContextSpeedProfile)
	return err
}

func writeFallbackPrismDir(
	ctx context.Context, inp fallbackPrismInputs, cfg map[string]any, libMap map[string]string, templateRaw []byte,
) (string, error) {
	if err := os.MkdirAll(inp.candDir, 0o700); err != nil {
		return "", err
	}
	tplPath := filepath.Join(inp.candDir, "chat-template.jinja")
	if err := evidence.AtomicBytes(tplPath, templateRaw); err != nil {
		return "", err
	}
	tplRec, err := config.HashFile(ctx, tplPath, "")
	if err != nil || tplRec.SHA256 != evidence.SHA256Bytes(templateRaw) {
		return "", errors.New("serialization_mismatch")
	}
	libRaw, err := canonicaljson.MarshalCompact(libMap)
	if err != nil {
		return "", err
	}
	if err := evidence.AtomicBytes(filepath.Join(inp.candDir, "engine-sha256.json"), libRaw); err != nil {
		return "", err
	}
	candPath := filepath.Join(inp.candDir, "candidate.toml")
	if err := config.WriteVerifiedTOML(candPath, cfg); err != nil {
		return "", err
	}
	prepDoc := map[string]any{
		"kind":                "config_candidate.v1",
		"schema_version":      int64(evidence.SchemaVersion),
		"out":                 inp.candDir,
		"model_requests_sent": 0,
		"ready_to_run":        false,
		"candidate":           candPath,
	}
	if err := writeAtomicPrivateJSON(filepath.Join(inp.candDir, "preparation.json"), prepDoc); err != nil {
		return "", err
	}
	return candPath, nil
}

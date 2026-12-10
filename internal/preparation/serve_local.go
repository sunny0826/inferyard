package preparation

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/provisioning"
)

func contextUnsupportedErr(requested int, maximum *int) error {
	if maximum != nil && *maximum > 0 {
		return provisioning.NewPrepError("model_context_unsupported", 2, map[string]any{
			"requested_context_size": requested,
			"max_context_size":       *maximum,
		})
	}
	return provisioning.NewPrepError("model_context_unsupported", 2, nil)
}

func checkGGUFContext(ctx context.Context, model string, contextSize int, capLimit *int) (map[string]any, error) {
	md, err := config.ReadGGUFMetadataContext(ctx, model)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, provisioning.NewPrepError("invalid_or_unreadable_gguf", 2, nil)
	}
	var tcPtr *int64
	if tc, ok := config.ReadGGUFTensorCount(model); ok {
		tcPtr = &tc
	}
	if config.IsAuxiliaryGGUF(model, md, tcPtr) {
		return nil, provisioning.NewPrepError("auxiliary_gguf_not_standalone", 2, nil)
	}
	arch, ok := md["general.architecture"].(string)
	if !ok || arch == "" {
		return nil, provisioning.NewPrepError("model_context_unsupported", 2, nil)
	}
	maxVal, ok := strictInt(md[arch+".context_length"])
	if !ok || maxVal <= 0 {
		return nil, provisioning.NewPrepError("model_context_unsupported", 2, nil)
	}
	effective := int(maxVal)
	if capLimit != nil && *capLimit > 0 && *capLimit < effective {
		effective = *capLimit
	}
	if contextSize > effective {
		return nil, contextUnsupportedErr(contextSize, &effective)
	}
	return md, nil
}

func directoryContextLimit(modelDir string) *int {
	cfgPath := evidence.JoinRaw(modelDir, "config.json")
	if !isRegularFile(cfgPath) {
		return nil
	}
	parsed, err := readStrictJSON(cfgPath, "invalid_input")
	if err != nil {
		return nil
	}
	raw, ok := parsed.(map[string]any)
	if !ok || raw == nil {
		return nil
	}
	if v, ok := strictInt(raw["max_position_embeddings"]); ok && v > 0 {
		out := int(v)
		return &out
	}
	if tc, ok := raw["text_config"].(map[string]any); ok && tc != nil {
		if v, ok := strictInt(tc["max_position_embeddings"]); ok && v > 0 {
			out := int(v)
			return &out
		}
	}
	return nil
}

func checkNinferContext(model string, contextSize int) (map[string]any, error) {
	info := platforms.InspectNinferFile(model, "")
	if strVal(info["status"]) != "available" {
		return nil, provisioning.NewPrepError("invalid_or_unreadable_ninfer", 2, nil)
	}
	if maxVal, ok := strictInt(info["context_length"]); ok && maxVal > 0 && contextSize > int(maxVal) {
		m := int(maxVal)
		return nil, contextUnsupportedErr(contextSize, &m)
	}
	return info, nil
}

func rejectLogicalAuxiliaryGGUF(rawPath, resolved string) error {
	if rawPath == "" {
		return nil
	}
	absRaw, err := evidence.AbsolutePreserveLinks(rawPath)
	if err != nil {
		absRaw = rawPath
	}
	parent, base := splitRawParentBase(absRaw)
	logical := absRaw
	if base != "" && base != "." && base != ".." {
		if rp, rErr := evidence.ResolvePathStrict(parent); rErr == nil {
			logical = filepath.Join(rp, base)
		}
	}
	if logical != resolved && config.IsAuxiliaryGGUF(logical, nil, nil) {
		return provisioning.NewPrepError("auxiliary_gguf_not_standalone", 2, nil)
	}
	return nil
}

func checkStrataContext(ctx context.Context, asset string, contextSize int, declaredLimit *int) error {
	if isRegularFile(asset) && lowerSuffix(asset) == ".gguf" {
		if _, err := checkGGUFContext(ctx, asset, contextSize, declaredLimit); err != nil {
			return err
		}
		if declaredLimit != nil && contextSize > *declaredLimit {
			return contextUnsupportedErr(contextSize, declaredLimit)
		}
		return nil
	}
	var limits []int
	if declaredLimit != nil {
		limits = append(limits, *declaredLimit)
	}
	if isDir(asset) {
		if dirLimit := directoryContextLimit(asset); dirLimit != nil {
			limits = append(limits, *dirLimit)
		}
	}
	if len(limits) > 0 {
		minCtx := limits[0]
		for _, v := range limits[1:] {
			if v < minCtx {
				minCtx = v
			}
		}
		if contextSize > minCtx {
			return contextUnsupportedErr(contextSize, &minCtx)
		}
	}
	return nil
}

func ensureMLXHubCacheEnv(env map[string]string, outDir string) (map[string]string, error) {
	var cands []string
	for _, raw := range []string{env["HF_HUB_CACHE"], os.Getenv("HF_HUB_CACHE")} {
		if raw != "" {
			cands = append(cands, raw)
		}
	}
	for _, raw := range []string{env["HF_HOME"], os.Getenv("HF_HOME")} {
		if raw != "" {
			cands = append(cands, evidence.JoinRaw(raw, "hub"))
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		cands = append(cands, filepath.Join(home, ".cache", "huggingface", "hub"))
	}
	for _, cand := range cands {
		if isDir(cand) {
			return env, nil
		}
	}
	cacheDir := filepath.Join(outDir, "hf-hub-cache")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, provisioning.NewPrepError("io_error", 4, nil)
	}
	out := make(map[string]string, len(env)+1)
	for k, v := range env {
		out[k] = v
	}
	out["HF_HUB_CACHE"] = cacheDir
	return out, nil
}

func prepareStrataModel(
	ctx context.Context, installation map[string]any, model, outDir string, contextSize, port int, system string, opts ServePrepareOptions,
) (asset, cfgPath, served, modelKind string, err error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", "", "", "", err
		}
	}
	resolved, err := ResolvePolystrataModel(PolystrataResolveOptions{
		Installation:   installation,
		ModelInput:     model,
		OutDir:         outDir,
		ContextSize:    &contextSize,
		System:         system,
		Port:           port,
		IncludeVision:  BoolPtr(true),
		ManagedLogPath: filepath.Join(outDir, "strata-engine.log"),
		GPUProbe:       opts.GPUProbe,
	})
	if err != nil {
		return "", "", "", "", err
	}
	declCtx, err := polystrataDeclaredContext(installation, model)
	if err != nil {
		return "", "", "", "", err
	}
	if err := checkStrataContext(ctx, resolved.ModelAsset, contextSize, declCtx); err != nil {
		return "", "", "", "", err
	}
	modelKind = "strata_pack"
	if isRegularFile(model) && lowerSuffix(model) == ".gguf" {
		modelKind = "gguf"
	}
	cfgPath = resolved.ConfigPath
	if resolved.DerivedConfig != nil {
		digest, dErr := canonicaljson.Digest(resolved.DerivedConfig, true)
		if dErr != nil {
			return "", "", "", "", dErr
		}
		fname := fmt.Sprintf("strata-serve-%s.json", digest[:12])
		written, wErr := writeAtomicJSON(ctx, outDir, fname, resolved.DerivedConfig)
		if wErr != nil {
			return "", "", "", "", wErr
		}
		cfgPath = written
	}
	return resolved.ModelAsset, cfgPath, resolved.ServedModel, modelKind, nil
}

func prepareDirectoryModel(family, model string, contextSize int, system, executable string) (string, string, error) {
	if !isDir(model) {
		return "", "", provisioning.NewPrepError("invalid_input", 2, nil)
	}
	hasMetal := system == "Darwin"
	if hasMetal && executable != "" {
		hasMetal = vllmVenvSupportsMetal(executable) != "cpu"
	}
	if err := CheckDirectoryEngineCompat(family, model, system, hasMetal); err != nil {
		return "", "", err
	}
	maximum := directoryContextLimit(model)
	if maximum == nil || contextSize > *maximum {
		return "", "", contextUnsupportedErr(contextSize, maximum)
	}
	return pathBaseRaw(model), "directory", nil
}

func prepareInstallation(
	ctx context.Context, opts ServePrepareOptions, model, outDir string, port int, system string,
) (map[string]any, error) {
	instTarget := opts.InstallationPath
	if instTarget == "" {
		return nil, provisioning.NewPrepError("invalid_input", 2, nil)
	}
	instPath := instTarget
	if isDir(instTarget) {
		instPath = evidence.JoinRaw(instTarget, "installation.json")
	}
	installation, err := engines.ReadInstallation(instPath)
	if err != nil {
		return nil, wrapPrepError(err)
	}
	family := strVal(installation["family"])

	var (
		resolvedModel = model
		polystrataCfg string
		served        string
		modelKind     string
		backend       string
	)
	switch {
	case isStrataFamily(family):
		resolvedModel, polystrataCfg, served, modelKind, err = prepareStrataModel(
			ctx, installation, model, outDir, opts.ContextSize, port, system, opts,
		)
	case family == "llama-cpp":
		if !isRegularFile(model) || lowerSuffix(model) != ".gguf" {
			return nil, provisioning.NewPrepError("invalid_input", 2, nil)
		}
		if err := rejectLogicalAuxiliaryGGUF(opts.ModelPath, model); err != nil {
			return nil, err
		}
		md, gErr := checkGGUFContext(ctx, model, opts.ContextSize, nil)
		if gErr != nil {
			return nil, gErr
		}
		served = strVal(md["general.name"])
		if served == "" {
			served = pathStem(model)
		}
		modelKind = "gguf"
		if system == "Darwin" {
			backend = defaultLlamaCppBackend(ctx, strVal(installation["executable"]), "Darwin", opts)
		}
	case family == "ninfer":
		if !isRegularFile(model) || lowerSuffix(model) != ".ninfer" {
			return nil, provisioning.NewPrepError("invalid_input", 2, nil)
		}
		info, nErr := checkNinferContext(model, opts.ContextSize)
		if nErr != nil {
			return nil, nErr
		}
		served = strVal(info["name"])
		if served == "" {
			served = pathStem(model)
		}
		modelKind = "ninfer"
	case isDirectoryFamily(family):
		served, modelKind, err = prepareDirectoryModel(family, model, opts.ContextSize, system, strVal(installation["executable"]))
	default:
		return nil, provisioning.NewPrepError("serve_family_unsupported", 2, nil)
	}
	if err != nil {
		return nil, err
	}

	omlxBase := ""
	if family == "omlx" {
		omlxBase = filepath.Join(outDir, "omlx-base")
		if err := os.MkdirAll(omlxBase, 0o755); err != nil {
			return nil, provisioning.NewPrepError("io_error", 4, nil)
		}
	}
	spec, err := BuildLocalLaunchSpec(LocalLaunchOptions{
		Installation:     installation,
		ModelPath:        resolvedModel,
		ServedModel:      served,
		ContextSize:      opts.ContextSize,
		Port:             port,
		PolystrataConfig: polystrataCfg,
		OMLXBasePath:     omlxBase,
		Standalone:       true,
		Backend:          backend,
		System:           system,
		StateDir:         opts.StateDir,
		DarwinNoMetal:    opts.DarwinNoMetal,
	})
	if err != nil {
		return nil, err
	}
	envMap := map[string]string{}
	if rawEnv, ok := installation["environment"].(map[string]any); ok {
		for k, v := range rawEnv {
			envMap[k] = anyToString(v)
		}
	} else if rawEnvStr, ok := installation["environment"].(map[string]string); ok {
		for k, v := range rawEnvStr {
			envMap[k] = v
		}
	}
	if family == "mlx-lm" || family == "omlx" {
		envMap, err = ensureMLXHubCacheEnv(envMap, outDir)
		if err != nil {
			return nil, err
		}
	}
	return servePlanDoc(
		spec.Argv, envMap, spec.WorkingDirectory, port,
		model, modelKind, opts.ContextSize, family, LocalAdapter, true,
	), nil
}

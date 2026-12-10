package config

import (
	"os"
	"path/filepath"

	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// ContextSpeedPlanOptions configures offline preview or freezing of a context-speed.v1 plan,
// matching config/context_speed_plan.py and `inferyard plan --preset context-speed`.
type ContextSpeedPlanOptions struct {
	// ConfigPath is the path to a .toml or .json config bound to zh-context-speed.
	// Ignored when Loaded is non-nil. Paths are resolved verbatim without trimming.
	ConfigPath string
	// OutDir is the target directory for WriteContextSpeedPlan (must not already exist).
	// Ignored by PrepareContextSpeedPlan. Paths are resolved verbatim without trimming.
	OutDir string
	// Loaded optionally supplies a pre-loaded config and bundle directly.
	Loaded *LoadedConfig
	// ExperimentID optionally pins experiment_id instead of generating "single-<uuid4hex>".
	ExperimentID string
}

func contextSpeedCaseFor(v any) (string, bool) {
	if !isStrictInt(v) {
		return "", false
	}
	iv, ok := asInt64(v)
	if !ok || iv < 0 || iv > 1<<30 {
		return "", false
	}
	cid, supported := ContextSpeedCases()[int(iv)]
	return cid, supported
}

// ContextSpeedExperiment constructs and validates the 5-repeat strict_fixed_length
// single-case experiment definition for context-speed.v1, matching
// config/context_speed_plan.py:experiment_for.
func ContextSpeedExperiment(cfg map[string]any, bundle map[string]any, experimentID string) (map[string]any, error) {
	if cond, ok := asMap(cfg["conditions"]); ok {
		if ctxRaw, hasCtx := cond["context_size"]; hasCtx && isStrictInt(ctxRaw) {
			if _, supported := contextSpeedCaseFor(ctxRaw); !supported {
				return nil, profileErr("context_unsupported")
			}
		}
	}

	singlePlan, err := CompileSinglePlan(cfg, bundle, experimentID)
	if err != nil {
		return nil, err
	}

	cond, _ := asMap(cfg["conditions"])
	caseID, supported := contextSpeedCaseFor(cond["context_size"])
	if !supported {
		return nil, profileErr("context_unsupported")
	}

	experiment := deepCopyMap(singlePlan["experiment"].(map[string]any))
	experiment["profile"] = ContextSpeedProfile
	experiment["name"] = "Context speed measurement"

	workloads, _ := asSlice(experiment["workloads"])
	workload, _ := asMap(workloads[0])
	workload["workload_id"] = "context-speed"
	workload["repeats"] = int64(5)
	workload["output_mode"] = FixedOutputMode
	workload["protocol"] = map[string]any{
		"kind":     "fixed",
		"case_ids": []any{caseID},
	}

	ex, _ := asMap(cfg["execution"])
	tel, _ := asMap(cfg["telemetry"])
	timeout, ok := toPyNum(ex["timeout_seconds"])
	if !ok {
		return nil, &evidence.ContractError{Field: "config.execution.timeout_seconds", Reason: "invalid type or non-finite number"}
	}
	idleWait, ok := toPyNum(ex["idle_wait_seconds"])
	if !ok {
		return nil, &evidence.ContractError{Field: "config.execution.idle_wait_seconds", Reason: "invalid type or non-finite number"}
	}
	baseline, ok := toPyNum(tel["baseline_seconds"])
	if !ok {
		return nil, &evidence.ContractError{Field: "config.telemetry.baseline_seconds", Reason: "invalid type or non-finite number"}
	}

	n3 := pyNum{isFloat: false, i: 3, f: 3}
	n5 := pyNum{isFloat: false, i: 5, f: 5}
	overhead := addPyNum(addPyNum(mulPyNum(n3, timeout), mulPyNum(n5, idleWait)), baseline)
	maxWall := mulPyNum(n5, addPyNum(timeout, overhead))

	workload["overhead_budget_seconds"] = overhead.toAny()
	budget, _ := asMap(experiment["budget"])
	budget["max_requests"] = int64(5)
	budget["max_wall_seconds"] = maxWall.toAny()

	if _, err := ClassifyWorkloadInputs(workload, cfg, bundle, ContextSpeedProfile); err != nil {
		return nil, err
	}
	return experiment, nil
}

// PrepareContextSpeedPlan previews a context-speed.v1 frozen plan without writing OutDir,
// matching config/context_speed_plan.py:freeze(loaded, destination=None).
func PrepareContextSpeedPlan(opts ContextSpeedPlanOptions) (map[string]any, error) {
	return freezeContextSpeedPlan(opts, false)
}

// WriteContextSpeedPlan atomically freezes a context-speed.v1 plan directory at opts.OutDir,
// matching config/context_speed_plan.py:freeze(loaded, destination=outDir).
func WriteContextSpeedPlan(opts ContextSpeedPlanOptions) (map[string]any, error) {
	if opts.OutDir == "" {
		return nil, &evidence.ContractError{Field: "out", Reason: "output directory required"}
	}
	return freezeContextSpeedPlan(opts, true)
}

func freezeContextSpeedPlan(opts ContextSpeedPlanOptions, write bool) (map[string]any, error) {
	loaded := opts.Loaded
	if loaded == nil {
		if opts.ConfigPath == "" {
			return nil, &evidence.ContractError{Field: "config", Reason: "config path required"}
		}
		var err error
		loaded, err = LoadConfigWithBundle(opts.ConfigPath)
		if err != nil {
			return nil, err
		}
	}
	if err := RequireBundleReview(loaded.Bundle); err != nil {
		return nil, err
	}
	cfg := deepCopyMap(loaded.Config)
	experiment, err := ContextSpeedExperiment(cfg, loaded.Bundle, opts.ExperimentID)
	if err != nil {
		return nil, err
	}

	workloads, _ := asSlice(experiment["workloads"])
	workload, _ := asMap(workloads[0])
	cfgBundle, _ := asMap(cfg["bundle"])
	cfgBundle["path"] = "bundle.json"

	cfgRaw, err := canonicaljson.MarshalCompact(cfg)
	if err != nil {
		return nil, err
	}
	bundleRaw, err := canonicaljson.MarshalCompact(loaded.Bundle)
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "inferyard-context-speed-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	for _, item := range []struct {
		kind string
		raw  []byte
	}{
		{kind: "config", raw: cfgRaw},
		{kind: "bundle", raw: bundleRaw},
	} {
		name := item.kind + ".json"
		if err := os.WriteFile(filepath.Join(tmpDir, name), item.raw, 0o644); err != nil {
			return nil, err
		}
		workload[item.kind] = map[string]any{
			"path":   name,
			"sha256": evidence.SHA256Bytes(item.raw),
		}
	}

	expRaw, err := canonicaljson.MarshalCompact(experiment)
	if err != nil {
		return nil, err
	}
	sourcePath := filepath.Join(tmpDir, "preset.json")
	if err := os.WriteFile(sourcePath, expRaw, 0o644); err != nil {
		return nil, err
	}

	origin := ""
	if loaded.Source != "" {
		resolvedParent, err := resolvePath(filepath.Dir(loaded.Source))
		if err != nil {
			return nil, err
		}
		origin = resolvedParent
	}

	if !write {
		plan, _, err := PreparePlan(sourcePath, origin)
		if err != nil {
			return nil, err
		}
		return plan, nil
	}
	return WritePlan(sourcePath, opts.OutDir, origin)
}

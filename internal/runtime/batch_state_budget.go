package runtime

import (
	"context"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"

	"inferyard/internal/config"
	"inferyard/internal/engines"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
)

func collectMissingPlanArtifacts(srcRoot string, plan map[string]any, artifacts map[string][]byte) error {
	refs := make([]map[string]any, 0)
	if exp := asMap(plan["experiment"]); exp != nil {
		for _, w := range asMapSlice(exp["workloads"]) {
			if c := asMap(w["config"]); c != nil {
				refs = append(refs, c)
			}
			if b := asMap(w["bundle"]); b != nil {
				refs = append(refs, b)
			}
		}
	}
	for _, b := range asMapSlice(plan["runtime_bindings"]) {
		if c := asMap(b["config"]); c != nil {
			refs = append(refs, c)
		}
	}
	for _, ref := range refs {
		rel := asString(ref["path"])
		if _, ok := artifacts[rel]; ok {
			continue
		}
		_, raw, err := config.SourceBytes(srcRoot, ref)
		if err != nil {
			return err
		}
		artifacts[rel] = raw
	}
	return nil
}

func rebindWorkloads(frozenDir string, frozen *config.FrozenPlan) map[string]*config.LoadedConfig {
	workloadsByID := map[string]map[string]any{}
	if exp := asMap(frozen.Plan["experiment"]); exp != nil {
		for _, w := range asMapSlice(exp["workloads"]) {
			workloadsByID[asString(w["workload_id"])] = w
		}
	}
	out := make(map[string]*config.LoadedConfig, len(frozen.Workloads))
	for _, binding := range asMapSlice(frozen.Plan["runtime_bindings"]) {
		wid := asString(binding["workload_id"])
		src := frozen.Workloads[wid]
		if src == nil {
			continue
		}
		cfgCopy, _ := deepCopyAny(src.Config).(map[string]any)
		if bnd := asMap(cfgCopy["bundle"]); bnd != nil {
			bndRel := asString(asMap(workloadsByID[wid]["bundle"])["path"])
			bnd["path"] = filepath.Join(frozenDir, filepath.FromSlash(bndRel))
		}
		bindCfgRel := asString(asMap(binding["config"])["path"])
		out[wid] = &config.LoadedConfig{
			Source:              filepath.Join(frozenDir, filepath.FromSlash(bindCfgRel)),
			Config:              cfgCopy,
			Bundle:              src.Bundle,
			SourceData:          src.SourceData,
			SourceMediaType:     src.SourceMediaType,
			SourceMissingReason: src.SourceMissingReason,
		}
	}
	return out
}

// RemainingBudget computes remaining experiment wall budget in seconds from sealed execution_budget
// observations (falling back to trial total_budget_seconds when absent), matching batch_state.py:remaining_budget.
func RemainingBudget(plan map[string]any, history PlanHistory) (float64, error) {
	trialsByID := map[string]map[string]any{}
	for _, t := range asMapSlice(plan["trials"]) {
		trialsByID[asString(t["trial_id"])] = t
	}
	var spent float64
	for _, r := range history.Runs {
		if r == nil || r.Trial == nil {
			continue
		}
		tid := asString(r.Trial.Run["trial_id"])
		trial, ok := trialsByID[tid]
		if !ok {
			return 0, evidence.NewEvidenceError("batch_run_identity_mismatch")
		}
		ev, err := evidence.LoadTrialEvidence(r.Path, evidence.LoadOptions{AllowUnsealed: true, Projection: true})
		if err != nil {
			return 0, err
		}
		var value map[string]any
		if ev.Manifest() != nil {
			value, err = ev.Observation("execution_budget", "finalizing", "")
			if err != nil {
				return 0, err
			}
		}
		if value == nil {
			tb, _ := asFloat64(trial["total_budget_seconds"])
			spent += tb
			continue
		}
		secs, secsOK := asFloat64(value["elapsed_seconds"])
		if asString(value["run_id"]) != asString(r.Trial.Run["run_id"]) || !secsOK || math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 0 {
			return 0, evidence.NewEvidenceError("invalid_execution_budget_evidence")
		}
		ref, err := ev.ObservationRef("execution_budget", "finalizing", "")
		if err != nil || ref == nil {
			return 0, evidence.NewEvidenceError("budget_evidence_not_sealed")
		}
		manifestFiles := asMap(ev.Manifest()["files"])
		if _, sealed := manifestFiles[asString(ref["path"])]; !sealed {
			return 0, evidence.NewEvidenceError("budget_evidence_not_sealed")
		}
		if err := evidence.VerifyReference(r.Path, ref, nil); err != nil {
			return 0, err
		}
		spent += secs
	}
	maxWall, _ := asFloat64(asMap(asMap(plan["experiment"])["budget"])["max_wall_seconds"])
	if rem := maxWall - spent; rem > 0 {
		return rem, nil
	}
	return 0, nil
}

// ApplyLocalBinding verifies a local-engine-binding.v1 JSON file against cfg and attaches its
// binding_path and binding_sha256 to cfg["endpoint"], matching batch_state.py:apply_local_binding.
func ApplyLocalBinding(ctx context.Context, cfg map[string]any, bindingPath string) error {
	if !evidence.IsLocalConfig(cfg) {
		return &evidence.PreflightError{Code: "local_engine_profile_required"}
	}
	id, err := config.HashFile(ctx, bindingPath, "")
	if err != nil {
		return err
	}
	binding, _, err := config.ReadBoundJSON(ctx, id.Path, id.SHA256)
	if err != nil {
		return err
	}
	if _, err := evidence.ValidateLocalBinding(binding, cfg); err != nil {
		return err
	}
	ep := asMap(cfg["endpoint"])
	ep["binding_path"] = id.Path
	ep["binding_sha256"] = id.SHA256
	return nil
}

// BindService returns a copy of loaded with updated endpoint/PID/startup_args/local binding and
// the service_binding observation payload, matching batch_state.py:bind_service.
func BindService(ctx context.Context, loaded *config.LoadedConfig, opts ServiceBindOptions) (*config.LoadedConfig, map[string]any, error) {
	if loaded == nil || loaded.Config == nil {
		return nil, nil, evidence.NewEvidenceError("invalid_config")
	}
	cfg, _ := deepCopyAny(loaded.Config).(map[string]any)
	ep := asMap(cfg["endpoint"])
	original, _ := deepCopyAny(ep).(map[string]any)

	if (opts.EndpointURL == "") != (opts.ServerPID == nil) {
		return nil, nil, &evidence.PreflightError{Code: "service_binding_requires_endpoint_and_pid"}
	}
	ticksFn := opts.ProcessStartTicks
	if ticksFn == nil {
		ticksFn = platforms.ProcessStartTicks
	}
	if opts.EndpointURL != "" {
		ticks, err := mapProcessStartTicks(ticksFn, *opts.ServerPID)
		if err != nil {
			return nil, nil, err
		}
		ep["url"] = opts.EndpointURL
		ep["server_pid"] = int64(*opts.ServerPID)
		ep["process_start_ticks"] = ticks
		parsed, err := url.Parse(opts.EndpointURL)
		if err != nil {
			return nil, nil, &evidence.PreflightError{Code: "invalid_endpoint_url"}
		}
		port := parsed.Port()
		if port == "" {
			if parsed.Scheme == "https" {
				port = "443"
			} else {
				port = "80"
			}
		}
		shortPort := parsed.Port()
		if shortPort == "" {
			shortPort = "80"
		}
		if eng := asMap(cfg["engine"]); eng != nil {
			replaced := engines.ReplaceStartupArguments(toStringSlice(eng["startup_args"]), map[string]string{
				"--host": parsed.Hostname(),
				"--port": port,
				"-p":     shortPort,
			})
			anyArgs := make([]any, len(replaced))
			for i, a := range replaced {
				anyArgs[i] = a
			}
			eng["startup_args"] = anyArgs
		}
	}
	if opts.APIKeyEnv != "" {
		ep["api_key_env"] = opts.APIKeyEnv
	}
	if opts.ServiceBindingPath != "" {
		if err := ApplyLocalBinding(ctx, cfg, opts.ServiceBindingPath); err != nil {
			return nil, nil, err
		}
	} else if evidence.IsLocalConfig(cfg) && opts.EndpointURL != "" {
		return nil, nil, &evidence.PreflightError{Code: "local_engine_service_binding_required"}
	}
	if err := config.ValidateRuntimeConfig(cfg); err != nil {
		return nil, nil, err
	}
	source := "frozen_configuration"
	if opts.EndpointURL != "" {
		source = "operator_binding"
	}
	binding := map[string]any{
		"schema_version":     int64(evidence.SchemaVersion),
		"source":             source,
		"previous_endpoint":  original,
		"effective_endpoint": ep,
	}
	nextLoaded := *loaded
	nextLoaded.Config = cfg
	return &nextLoaded, binding, nil
}

func mapProcessStartTicks(fn func(int) (int64, error), pid int) (int64, error) {
	ticks, err := fn(pid)
	if err != nil {
		var pe *evidence.PreflightError
		if errors.As(err, &pe) {
			return 0, err
		}
		if errors.Is(err, os.ErrNotExist) {
			return 0, &evidence.PreflightError{Code: "service_process_unavailable"}
		}
		return 0, &evidence.PreflightError{Code: "service_identity_unreadable", Message: strconv.Itoa(pid) + ": " + err.Error()}
	}
	return ticks, nil
}

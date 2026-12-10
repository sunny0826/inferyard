package runtime

import (
	"context"
	"slices"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/scoring"
)

func defaultAdapterFactory(cfg map[string]any, opts adapters.Options) (adapters.Adapter, error) {
	return adapters.BuildAdapter(cfg, opts)
}

func defaultSamplerFactory(
	sink platforms.TrialSamplerSink,
	cfg map[string]any,
	startEnv map[string]any,
	batch bool,
) platforms.LiveSampler {
	opts := platforms.LiveSamplerOptions{
		Sink:             sink,
		Config:           cfg,
		StartEnvironment: startEnv,
	}
	adapterName := asString(asMap(cfg["engine"])["adapter"])
	if adapterName == adapters.KVMemAdapterID || adapterName == adapters.NInferAdapterID {
		return platforms.NewMemorySampler(opts)
	}
	if platforms.ResourceCollectorID("") == "windows-resource.v1" && !batch {
		return platforms.NewMemorySampler(opts)
	}
	return platforms.NewResourceSampler(opts)
}

func defaultGuard(ctx context.Context, cfg map[string]any, files []config.FileIdentity) error {
	for _, item := range files {
		if !item.Unchanged() {
			return &evidence.PreflightError{Code: "identity_file_changed"}
		}
	}
	if evidence.IsLocalConfig(cfg) {
		_, err := adapters.VerifyBoundLocalService(ctx, cfg, files)
		return err
	}
	if len(files) < 2 {
		return &evidence.PreflightError{Code: "identity_file_unreadable"}
	}
	_, address, port, err := ServiceOrigin(asString(asMap(cfg["endpoint"])["url"]))
	if err != nil {
		return err
	}
	_, err = verifyNonLocalProcess(cfg, files[0], files[1], address, port, platforms.PlatformName(), files, PreflightOptions{})
	return err
}

func filesOnlyGuard(_ context.Context, _ map[string]any, files []config.FileIdentity) error {
	for _, item := range files {
		if !item.Unchanged() {
			return &evidence.PreflightError{Code: "identity_file_changed"}
		}
	}
	return nil
}

func transportConfig(cfg map[string]any, adapter adapters.Adapter) map[string]any {
	if adapter == nil || adapter.Origin() == "" {
		return cfg
	}
	cp, _ := deepCopyAny(cfg).(map[string]any)
	ep := asMap(cp["endpoint"])
	if ep != nil {
		ep["url"] = adapter.Origin()
	}
	return cp
}

func fileIdentitiesToMaps(files []config.FileIdentity) []any {
	out := make([]any, len(files))
	for i, f := range files {
		out[i] = map[string]any{
			"path":     f.Path,
			"sha256":   f.SHA256,
			"size":     f.Size,
			"device":   int64(f.Device),
			"inode":    int64(f.Inode),
			"mtime_ns": f.MtimeNS,
		}
	}
	return out
}

func requireExecutionSupport(plan map[string]any, workloads map[string]*config.LoadedConfig) error {
	exp := asMap(plan["experiment"])
	defVers := asMap(exp["definition_versions"])
	expected := map[string]any{
		"measurement": "phase2.v1",
		"scoring":     scoring.ScorerVersion,
		"comparison":  "phase2.v1",
	}
	if !evidence.ValuesEqual(defVers, expected) {
		return &evidence.ContractError{
			Field:  "experiment.definition_versions",
			Reason: "unsupported execution definitions",
		}
	}
	supported := adapters.SupportedAdapters()
	for _, w := range asMapSlice(exp["workloads"]) {
		wid := asString(w["workload_id"])
		loaded := workloads[wid]
		if loaded == nil || loaded.Config == nil {
			return &evidence.ContractError{Field: "config.engine.adapter", Reason: "adapter is not implemented"}
		}
		adapterID := asString(asMap(loaded.Config["engine"])["adapter"])
		if !slices.Contains(supported, adapterID) {
			return &evidence.ContractError{Field: "config.engine.adapter", Reason: "adapter is not implemented"}
		}
	}
	return nil
}

func hasDup(items []string) bool {
	seen := make(map[string]bool, len(items))
	for _, s := range items {
		if seen[s] {
			return true
		}
		seen[s] = true
	}
	return false
}

func compactCopyMap(m map[string]any) map[string]any {
	cp, _ := deepCopyAny(m).(map[string]any)
	if cp == nil {
		return map[string]any{}
	}
	return cp
}

package runtime

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/platforms"
	"inferyard/internal/reporting"
)

func hasOverheadCustomHooks(opts OverheadOptions) bool {
	return opts.AdapterFactory != nil || opts.PreflightFn != nil ||
		opts.OnSamplerFactory != nil || opts.OffSamplerFactory != nil
}

func resolveOverheadTrial(frozen *config.FrozenPlan, trialID string) (map[string]any, *config.LoadedConfig, error) {
	trial, err := trialFor(frozen.Plan, trialID)
	if err != nil {
		return nil, nil, err
	}
	wid := asString(trial["workload_id"])
	var workload map[string]any
	for _, w := range asMapSlice(asMap(frozen.Plan["experiment"])["workloads"]) {
		if asString(w["workload_id"]) == wid {
			workload = w
			break
		}
	}
	if workload == nil {
		return nil, nil, evidence.NewEvidenceError("trial_not_in_plan")
	}
	if asString(asMap(workload["protocol"])["kind"]) != "fixed" {
		return nil, nil, evidence.NewEvidenceError("overhead_requires_fixed_workload")
	}
	loaded := frozen.Workloads[wid]
	if loaded == nil || loaded.Config == nil || loaded.Bundle == nil {
		return nil, nil, evidence.NewEvidenceError("invalid_frozen_plan")
	}
	return trial, loaded, nil
}

func buildOverheadProtocol(
	trial map[string]any,
	loaded *config.LoadedConfig,
	sourceID string,
	opts OverheadOptions,
) (map[string]any, error) {
	cfgSHA, err := canonicaljson.Digest(loaded.Config, true)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_overhead_identity")
	}
	bundleSHA, err := canonicaljson.Digest(loaded.Bundle, true)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_overhead_identity")
	}
	intervalMS, _ := strictInt64(asMap(loaded.Config["telemetry"])["interval_ms"])
	collector := opts.ResourceCollector
	if collector == "" {
		collector = platforms.ResourceCollectorID(opts.ProcRoot)
	}
	var firstEventTol, engineRateTol, blockGapTol any
	if opts.FirstEventToleranceRatio != nil {
		firstEventTol = *opts.FirstEventToleranceRatio
	}
	if opts.EngineRateToleranceRatio != nil {
		engineRateTol = *opts.EngineRateToleranceRatio
	}
	if opts.BlockGapToleranceMS != nil {
		blockGapTol = *opts.BlockGapToleranceMS
	}
	return reporting.FreezeOverheadProtocol(reporting.FreezeOverheadProtocolOptions{
		CaseIDs:                  toStringSlice(trial["case_order"]),
		IntervalMS:               intervalMS,
		ToleranceRatio:           opts.ToleranceRatio,
		MaxWallSeconds:           opts.MaxWallSeconds,
		ConfigSHA256:             cfgSHA,
		BundleSHA256:             bundleSHA,
		ToolSourceSHA256:         sourceID,
		CommonObserver:           opts.CommonObserver,
		BoundaryObserver:         opts.BoundaryObserver,
		FirstEventToleranceRatio: firstEventTol,
		EngineRateToleranceRatio: engineRateTol,
		BlockGapToleranceMS:      blockGapTol,
		ResourceCollector:        collector,
	})
}

func initOverheadOutputDir(rawOut string, protocol map[string]any) (string, string, error) {
	resolvedOut, err := createFreshOutputDir(rawOut, nil)
	if err != nil {
		return "", "", err
	}
	protoBytes, err := canonicaljson.MarshalCompact(protocol)
	if err != nil {
		return "", "", err
	}
	if err := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "protocol.json"), protoBytes, false); err != nil {
		return "", "", err
	}
	trialsPath := evidence.JoinRaw(resolvedOut, "trials.json")
	emptyTrials, err := canonicaljson.MarshalCompact([]map[string]any{})
	if err != nil {
		return "", "", err
	}
	if err := evidence.AtomicBytesWithOverwrite(trialsPath, emptyTrials, false); err != nil {
		return "", "", err
	}
	return resolvedOut, trialsPath, nil
}

func finalizeOverheadResult(
	resolvedOut string,
	protocol map[string]any,
	trials []map[string]any,
	code int,
	began time.Time,
	execErr error,
) (map[string]any, string, error) {
	result, assessErr := reporting.AssessOverhead(protocol, trials)
	if assessErr != nil {
		if execErr != nil {
			return nil, resolvedOut, execErr
		}
		return nil, resolvedOut, assessErr
	}
	elapsed := time.Since(began).Seconds()
	if elapsed < 0 {
		elapsed = 0
	}
	result["execution_exit_code"] = int64(code)
	result["elapsed_seconds"] = elapsed
	result["performance_comparison_eligible"] = false
	resBytes, mErr := canonicaljson.MarshalCompact(result)
	if mErr != nil {
		if execErr != nil {
			return nil, resolvedOut, execErr
		}
		return nil, resolvedOut, mErr
	}
	if wErr := evidence.AtomicBytesWithOverwrite(evidence.JoinRaw(resolvedOut, "result.json"), resBytes, false); wErr != nil {
		if execErr != nil {
			return nil, resolvedOut, execErr
		}
		return nil, resolvedOut, wErr
	}
	if execErr != nil {
		return nil, resolvedOut, execErr
	}
	return result, resolvedOut, nil
}

func buildOverheadDeps(mode string, opts OverheadOptions) *TrialDependencies {
	clk := opts.ClockNS
	if clk == nil {
		clk = adapters.MonotonicNS
	}
	return &TrialDependencies{
		Preflight:         opts.PreflightFn,
		Adapter:           opts.AdapterFactory,
		Sampler:           overheadSamplerFactory(mode, opts),
		Guard:             opts.GuardFn,
		Scorer:            opts.ScorerFn,
		Environment:       opts.EnvironmentFn,
		ProcessStartTicks: opts.ProcessStartTicksFn,
		LockPath:          opts.LockPath,
		StatePath:         opts.StatePath,
		ClockNS:           clk,
	}
}

func overheadSamplerFactory(mode string, opts OverheadOptions) SamplerFactoryFunc {
	if mode == "on" && opts.OnSamplerFactory != nil {
		return opts.OnSamplerFactory
	}
	if mode == "off" && opts.OffSamplerFactory != nil {
		return opts.OffSamplerFactory
	}
	return func(sink platforms.TrialSamplerSink, cfg map[string]any, startEnv map[string]any, _ bool) platforms.LiveSampler {
		so := platforms.LiveSamplerOptions{
			Sink:             sink,
			Config:           cfg,
			StartEnvironment: startEnv,
			StartTicksFn:     opts.ProcessStartTicksFn,
			ClockNS:          opts.ClockNS,
			ProcRoot:         opts.ProcRoot,
			DisableGPU:       opts.DisableGPU,
			DisableSensors:   opts.DisableSensors,
		}
		if opts.EnvironmentFn != nil {
			envFn := opts.EnvironmentFn
			so.EnvironmentFn = func(ctx context.Context, _ map[string]any) (map[string]any, error) {
				return envFn(ctx)
			}
		}
		if mode == "on" {
			return platforms.NewResourceSampler(so)
		}
		if opts.BoundaryObserver {
			return platforms.NewBoundaryOnlySampler(so)
		}
		if opts.CommonObserver {
			return platforms.NewEnvironmentOnlySampler(so)
		}
		return platforms.NewResourceOffSampler(so)
	}
}

func buildOverheadTrialEntry(
	outputRoot, mode string,
	protocol map[string]any,
	outcome TrialOutcome,
) (map[string]any, error) {
	relPath, err := filepath.Rel(outputRoot, outcome.Path)
	if err != nil {
		return nil, err
	}
	manifestSHA, _, err := evidence.SHA256File(evidence.JoinRaw(outcome.Path, "manifest.json"))
	if err != nil {
		return nil, err
	}
	var reqs []map[string]any
	if outcome.Trial != nil {
		reqs = outcome.Trial.Requests
	}
	_, firstEvents := protocol["first_event_contract"]
	_, engineRates := protocol["engine_rate_contract"]
	_, blockGaps := protocol["block_gap_contract"]
	projected := make([]map[string]any, len(reqs))
	for i, row := range reqs {
		projected[i] = reporting.OverheadRequestProjection(row, firstEvents, engineRates, blockGaps)
	}
	return map[string]any{
		"mode":            mode,
		"protocol_sha256": protocol["protocol_sha256"],
		"run_id":          outcome.RunID,
		"completed":       outcome.Code == 0 && asString(outcome.Summary["stop_reason"]) == "plan_finished",
		"path":            filepath.ToSlash(relPath),
		"manifest_sha256": manifestSHA,
		"requests":        projected,
	}, nil
}

func formatOverheadResult(result map[string]any, outRoot string) RunResult {
	evDir := outRoot
	if execCode, ok := strictInt64(result["execution_exit_code"]); ok && execCode == 130 {
		return RunResult{
			ExitCode:     130,
			Status:       "interrupted",
			Completeness: "incomplete",
			EvidenceDir:  &evDir,
			Limitations:  []string{"cancelled"},
			Details:      result,
			Stderr:       "cancelled\n",
		}
	}
	code := reporting.OverheadCheckExitCode(result)
	status := "not_passed"
	if code == 0 {
		status = "passed"
	}
	completeness := "incomplete"
	if asString(result["status"]) == "evaluated" {
		completeness = "complete"
	}
	return RunResult{
		ExitCode:     code,
		Status:       status,
		Completeness: completeness,
		EvidenceDir:  &evDir,
		Limitations:  toStringSlice(result["limitations"]),
		Details:      result,
	}
}

func checkLiveEntry(ctx context.Context, platformOS string, customHooks bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if platformOS == "" {
		platformOS = runtime.GOOS
	}
	if platformOS == "windows" && !customHooks {
		return &evidence.PreflightError{Code: "windows_phase2_live_not_supported"}
	}
	return nil
}

func loadOverheadTrial(opts OverheadOptions) (*config.FrozenPlan, map[string]any, *config.LoadedConfig, error) {
	if opts.PlanPath == "" || strings.ContainsRune(opts.PlanPath, '\x00') {
		return nil, nil, nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if err := rejectRawOutputSymlink(opts.OutputRoot); err != nil {
		return nil, nil, nil, err
	}
	planFile, err := resolvePlanFilePath(opts.PlanPath)
	if err != nil {
		return nil, nil, nil, err
	}
	frozen, err := config.ReadFrozenPlan(planFile)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := requireExecutionSupport(frozen.Plan, frozen.Workloads); err != nil {
		return nil, nil, nil, err
	}
	trial, loaded, err := resolveOverheadTrial(frozen, opts.TrialID)
	if err != nil {
		return nil, nil, nil, err
	}
	return frozen, trial, loaded, nil
}

func rejectRawOutputSymlink(raw string) error {
	if raw == "" || strings.ContainsRune(raw, '\x00') {
		return evidence.NewEvidenceError("unsafe_evidence_path")
	}
	vol := filepath.VolumeName(raw)
	rest := raw[len(vol):]
	for len(rest) > 1 && (rest[len(rest)-1] == '/' || (runtime.GOOS == "windows" && rest[len(rest)-1] == '\\')) {
		rest = rest[:len(rest)-1]
	}
	trimmed := vol + rest
	if info, err := os.Lstat(trimmed); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return evidence.NewEvidenceError("unsafe_evidence_symlink")
	}
	return nil
}

func createFreshOutputDir(rawOut string, inputs []string) (string, error) {
	resolved, err := evidence.ResolvePath(rawOut)
	if err != nil {
		return "", err
	}
	if err := evidence.NewOutput(resolved, inputs); err != nil {
		return "", err
	}
	if strict, err := evidence.ResolvePathStrict(resolved); err == nil {
		return strict, nil
	}
	return resolved, nil
}

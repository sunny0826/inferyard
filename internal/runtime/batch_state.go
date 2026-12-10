package runtime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// BatchState holds the opened batch directory layout (batch.json, frozen-plan/, runs/) and
// verified frozen plan bindings.
type BatchState struct {
	Root         string
	BatchFile    string
	FrozenDir    string
	FrozenPlan   *config.FrozenPlan
	RunsDir      string
	Metadata     map[string]any
	Plan         map[string]any
	PlanSHA256   string
	Workloads    map[string]*config.LoadedConfig
	Diagnostic   bool
	SourceID     string
	ResumeFrom   string
	SealedTrials []map[string]any

	mu sync.Mutex
}

// BatchOpenOptions configures OpenOrCreateBatchStateWithOptions.
type BatchOpenOptions struct {
	PlanDir        string
	OutputRoot     string
	ResumeFrom     string
	Diagnostic     bool
	SourceIdentity string
}

// PlanHistory holds ordered verified batch runs, diagnostics, and any comparison-plan stop.
type PlanHistory struct {
	Root           string
	Runs           []*analysis.BatchRun
	Diagnostics    []map[string]any
	ComparisonStop map[string]any
}

// ServiceBindOptions configures BindService endpoint/PID/local-binding overrides.
type ServiceBindOptions struct {
	EndpointURL        string
	ServerPID          *int
	APIKeyEnv          string
	ServiceBindingPath string
	ProcessStartTicks  func(pid int) (int64, error)
}

var defaultToolSourceID = sync.OnceValue(func() string {
	h := sha256.New()
	if info, ok := debug.ReadBuildInfo(); ok && info != nil {
		_, _ = h.Write([]byte(info.Main.Path))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(info.Main.Version))
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" || s.Key == "vcs.time" || s.Key == "vcs.modified" {
				_, _ = h.Write([]byte{0})
				_, _ = h.Write([]byte(s.Key))
				_, _ = h.Write([]byte{'='})
				_, _ = h.Write([]byte(s.Value))
			}
		}
	} else {
		_, _ = h.Write([]byte("inferyard-go-runtime"))
	}
	return hex.EncodeToString(h.Sum(nil))
})

// OpenOrCreateBatchState opens an existing batch directory or initializes a new frozen batch snapshot,
// matching runtime/batch_state.py:open_batch.
func OpenOrCreateBatchState(planDir, outputRoot string, resumeFrom string) (*BatchState, error) {
	return OpenOrCreateBatchStateWithOptions(BatchOpenOptions{
		PlanDir:    planDir,
		OutputRoot: outputRoot,
		ResumeFrom: resumeFrom,
	})
}

// OpenOrCreateBatchStateWithOptions opens or creates a batch with explicit diagnostic and provenance options.
func OpenOrCreateBatchStateWithOptions(opts BatchOpenOptions) (*BatchState, error) {
	resume := opts.ResumeFrom != ""
	var resolvedResume string
	outputRoot := opts.OutputRoot
	if resume {
		res, err := evidence.ResolvePath(opts.ResumeFrom)
		if err != nil {
			return nil, evidence.NewEvidenceError("resume_source_not_in_batch")
		}
		resolvedResume = res
		if outputRoot == "" {
			outputRoot = filepath.Dir(filepath.Dir(resolvedResume))
		}
	}
	if outputRoot == "" {
		return nil, &evidence.PreflightError{Code: "batch_output_root_required"}
	}
	root, err := evidence.ResolvePath(outputRoot)
	if err != nil {
		return nil, err
	}
	sourcePlan := ""
	if !resume && opts.PlanDir != "" {
		sourcePlan, err = resolvePlanFilePath(opts.PlanDir)
		if err != nil {
			return nil, err
		}
	}
	batchFile, err := evidence.LocalFile(root, "batch.json")
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Lstat(batchFile); statErr == nil {
		return openExistingBatch(root, batchFile, sourcePlan, resolvedResume, resume, opts.Diagnostic)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	}
	if resume {
		return nil, evidence.NewEvidenceError("batch_identity_or_tool_changed")
	}
	sourceID := opts.SourceIdentity
	if sourceID == "" {
		sourceID = defaultToolSourceID()
	}
	return createNewBatch(root, sourcePlan, opts.Diagnostic, sourceID)
}

func resolvePlanFilePath(planDir string) (string, error) {
	resolved, err := evidence.ResolvePath(planDir)
	if err != nil {
		return "", err
	}
	if info, statErr := os.Stat(resolved); statErr == nil && info.IsDir() {
		return evidence.JoinRaw(resolved, "plan.json"), nil
	}
	return resolved, nil
}

func openExistingBatch(root, batchFile, sourcePlan, resolvedResume string, resume, diagnostic bool) (*BatchState, error) {
	meta, err := evidence.ReadJSONObject(batchFile)
	if err != nil {
		return nil, evidence.NewEvidenceError("batch_identity_or_tool_changed")
	}
	if err := evidence.ValidateBatchEnvelope(meta, ""); err != nil {
		return nil, evidence.NewEvidenceError("batch_identity_or_tool_changed")
	}
	if resume {
		diagnostic = asBool(meta["diagnostic"])
	}
	frozenPlanFile, err := evidence.LocalFile(root, "frozen-plan/plan.json")
	if err != nil {
		return nil, err
	}
	frozen, err := config.ReadFrozenPlan(frozenPlanFile)
	if err != nil {
		return nil, err
	}
	for _, item := range frozen.Workloads {
		cls, cErr := config.ClassifyVerifiedInputs(frozen.Plan, item.Config, item.Bundle)
		if cErr != nil {
			return nil, cErr
		}
		if cls != "" {
			return nil, &evidence.PreflightError{Code: "context_speed_requires_new_plan_and_batch"}
		}
	}
	planSHA := asString(frozen.Plan["plan_sha256"])
	sv, svOK := strictInt64(meta["schema_version"])
	if !svOK || sv != evidence.SchemaVersion || asString(meta["plan_sha256"]) != planSHA || asBool(meta["diagnostic"]) != diagnostic {
		return nil, evidence.NewEvidenceError("batch_identity_or_tool_changed")
	}
	if sourcePlan != "" {
		srcFrozen, sErr := config.ReadFrozenPlan(sourcePlan)
		if sErr != nil {
			return nil, sErr
		}
		if asString(srcFrozen.Plan["plan_sha256"]) != planSHA {
			return nil, evidence.NewEvidenceError("batch_plan_mismatch")
		}
	}
	frozenDir, err := evidence.LocalFile(root, "frozen-plan")
	if err != nil {
		return nil, err
	}
	runsDir, err := evidence.LocalFile(root, "runs")
	if err != nil {
		return nil, err
	}
	return &BatchState{
		Root:       root,
		BatchFile:  batchFile,
		FrozenDir:  frozenDir,
		FrozenPlan: frozen,
		RunsDir:    runsDir,
		Metadata:   meta,
		Plan:       frozen.Plan,
		PlanSHA256: planSHA,
		Workloads:  frozen.Workloads,
		Diagnostic: diagnostic,
		SourceID:   asString(meta["tool_source_sha256"]),
		ResumeFrom: resolvedResume,
	}, nil
}

func createNewBatch(root, sourcePlan string, diagnostic bool, sourceID string) (*BatchState, error) {
	if sourcePlan == "" {
		return nil, evidence.NewEvidenceError("batch_source_plan_required")
	}
	frozen, err := config.ReadFrozenPlan(sourcePlan)
	if err != nil {
		return nil, err
	}
	if entries, rErr := os.ReadDir(root); rErr == nil && len(entries) > 0 {
		return nil, evidence.NewEvidenceError("new_batch_requires_empty_output_directory")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	root, err = evidence.ResolvePath(root)
	if err != nil {
		return nil, err
	}
	frozenDir := evidence.JoinRaw(root, "frozen-plan")
	if err := os.Mkdir(frozenDir, 0o755); err != nil {
		return nil, err
	}
	artifacts := make(map[string][]byte, len(frozen.Artifacts))
	for k, v := range frozen.Artifacts {
		artifacts[k] = v
	}
	if err := collectMissingPlanArtifacts(filepath.Dir(sourcePlan), frozen.Plan, artifacts); err != nil {
		return nil, err
	}
	for rel, raw := range artifacts {
		dst, lErr := evidence.LocalFile(frozenDir, rel)
		if lErr != nil {
			return nil, lErr
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return nil, err
		}
		if err := evidence.AtomicBytes(dst, raw); err != nil {
			return nil, err
		}
	}
	planBytes, err := canonicaljson.MarshalCompact(frozen.Plan)
	if err != nil {
		return nil, err
	}
	planDst, err := evidence.LocalFile(frozenDir, "plan.json")
	if err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytes(planDst, planBytes); err != nil {
		return nil, err
	}
	runsDir := evidence.JoinRaw(root, "runs")
	if err := os.Mkdir(runsDir, 0o755); err != nil {
		return nil, err
	}
	planSHA := asString(frozen.Plan["plan_sha256"])
	meta := map[string]any{
		"schema_version":     int64(evidence.SchemaVersion),
		"plan_sha256":        planSHA,
		"diagnostic":         diagnostic,
		"tool_source_sha256": sourceID,
	}
	if err := evidence.ValidateBatchEnvelope(meta, planSHA); err != nil {
		return nil, err
	}
	metaBytes, err := canonicaljson.MarshalCompact(meta)
	if err != nil {
		return nil, err
	}
	batchFile, err := evidence.LocalFile(root, "batch.json")
	if err != nil {
		return nil, err
	}
	if err := evidence.AtomicBytes(batchFile, metaBytes); err != nil {
		return nil, err
	}
	rebound := rebindWorkloads(frozenDir, frozen)
	return &BatchState{
		Root:       root,
		BatchFile:  batchFile,
		FrozenDir:  frozenDir,
		FrozenPlan: &config.FrozenPlan{Plan: frozen.Plan, Workloads: rebound, Artifacts: artifacts},
		RunsDir:    runsDir,
		Metadata:   meta,
		Plan:       frozen.Plan,
		PlanSHA256: planSHA,
		Workloads:  rebound,
		Diagnostic: diagnostic,
		SourceID:   sourceID,
	}, nil
}

// LoadPlanHistory replays all runs under state.RunsDir via internal/analysis + internal/evidence,
// matching runtime/history_read.py:load_plan_history.
func LoadPlanHistory(state *BatchState) (PlanHistory, error) {
	if state == nil || state.FrozenPlan == nil || state.Plan == nil {
		return PlanHistory{}, evidence.NewEvidenceError("invalid_frozen_plan")
	}
	ctx := context.Background()
	if !analysis.IsComparisonPlan(state.Plan) {
		res, err := analysis.BatchHistory(ctx, state.Root, state.FrozenPlan, analysis.BatchHistoryOptions{
			FullVerification: false,
		})
		if err != nil {
			return PlanHistory{}, err
		}
		return PlanHistory{Root: res.Root, Runs: res.Runs, Diagnostics: res.Diagnostics}, nil
	}
	res, err := analysis.HistoryDiagnostics(ctx, state.Root, state.FrozenPlan, analysis.BatchHistoryOptions{
		FullVerification: false,
	})
	if err != nil {
		return PlanHistory{}, err
	}
	runMaps := make([]map[string]any, 0, len(res.Runs))
	for _, r := range res.Runs {
		runMaps = append(runMaps, r.Trial.RawMap())
	}
	stop, err := analysis.ComparisonHistoryStop(state.Plan, runMaps, res.Diagnostics)
	if err != nil {
		return PlanHistory{}, err
	}
	return PlanHistory{Root: res.Root, Runs: res.Runs, Diagnostics: res.Diagnostics, ComparisonStop: stop}, nil
}

// RecordTrialSeal records a sealed trial on state and atomically persists the validated canonical
// batch.json envelope without adding non-schema keys.
func RecordTrialSeal(state *BatchState, trialRecord map[string]any) error {
	if state == nil || state.Root == "" || state.Metadata == nil {
		return evidence.NewEvidenceError("batch_identity_or_tool_changed")
	}
	if trialRecord == nil {
		return evidence.NewEvidenceError("invalid_trial_seal_record")
	}
	state.mu.Lock()
	defer state.mu.Unlock()

	if err := evidence.ValidateBatchEnvelope(state.Metadata, state.PlanSHA256); err != nil {
		return err
	}
	raw, err := canonicaljson.MarshalCompact(state.Metadata)
	if err != nil {
		return err
	}
	batchFile, err := evidence.LocalFile(state.Root, "batch.json")
	if err != nil {
		return err
	}
	if err := evidence.AtomicBytes(batchFile, raw); err != nil {
		return err
	}
	cp, _ := deepCopyAny(trialRecord).(map[string]any)
	state.SealedTrials = append(state.SealedTrials, cp)
	return nil
}

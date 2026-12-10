package analysis

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

// Rejection classification constants matching cli/src/inferyard/analysis/engine_comparison_v2.py.
const (
	ComparisonHistoryIdentityError = "comparison_history_identity_error"
	ComparisonUnplannedTrial       = "comparison_unplanned_trial"
	ComparisonRunPlanMismatch      = "run_plan_mismatch"
	ComparisonDuplicateAttempt     = "comparison_duplicate_trial_attempt"
)

var (
	runAllowedKeys = map[string]bool{
		"schema_version": true, "run_id": true, "kind": true, "execution_mode": true,
		"origin": true, "experiment_id": true, "trial_id": true, "plan_sha256": true,
		"parent_run_id": true, "relation": true, "tool_version": true, "tool_source_sha256": true,
		"implementation_identity": true, "definition_versions": true, "resumed_case_ids": true,
		"diagnostic": true,
	}
	selectionAllowedKeys = map[string]bool{
		"schema_version": true, "run_id": true, "trial_id": true, "case_ids": true,
		"scorer_sha256": true, "config_sha256": true, "bundle_sha256": true, "parent_events_sha256": true,
	}
	rejectionClassifications = map[string]bool{
		ComparisonHistoryIdentityError: true,
		ComparisonUnplannedTrial:       true,
		ComparisonRunPlanMismatch:      true,
		ComparisonDuplicateAttempt:     true,
	}
)

// BatchHistoryOptions configures frozen batch history reading, matching runtime/history_read.py.
type BatchHistoryOptions struct {
	FullVerification bool
	RetainBinding    bool
}

// BatchRun pairs a verified TrialData with its batch path and optional sealed service binding.
type BatchRun struct {
	Path                 string
	Trial                *TrialData
	ServiceBinding       map[string]any
	ServiceBindingSealed bool
}

// BatchHistoryResult holds ordered verified runs and per-run rejection diagnostics for one batch.
type BatchHistoryResult struct {
	Root        string
	Metadata    map[string]any
	Runs        []*BatchRun
	Trials      []*TrialData
	Diagnostics []map[string]any
}

// ImmutableConfig strips mutable endpoint/host/port and bundle path fields from cfg,
// matching cli/src/inferyard/runtime/history_read.py:immutable_config.
func ImmutableConfig(cfg map[string]any) map[string]any {
	if cfg == nil {
		return nil
	}
	copied, _ := deepCopyAny(cfg).(map[string]any)
	delete(copied, "endpoint")
	if eng := asMap(copied["engine"]); eng != nil {
		if rawArgs, ok := eng["startup_args"]; ok {
			eng["startup_args"] = argsWithoutEndpoint(stringSlice(rawArgs))
		}
	}
	if bnd := asMap(copied["bundle"]); bnd != nil {
		delete(bnd, "path")
	}
	return copied
}

// BatchHistory loads and verifies all runs in batchRoot fail-fast,
// matching cli/src/inferyard/runtime/history_read.py:history.
func BatchHistory(ctx context.Context, batchRoot string, frozen *config.FrozenPlan, opts BatchHistoryOptions) (*BatchHistoryResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if frozen == nil || frozen.Plan == nil {
		return nil, evidence.NewEvidenceError("invalid_frozen_plan")
	}
	resolved, err := resolveBatchPath(batchRoot)
	if err != nil {
		return nil, err
	}
	meta, err := historyScope(resolved)
	if err != nil {
		return nil, err
	}
	hctx := historyContext{
		root: resolved, plan: frozen.Plan, loaded: frozen.Workloads, metadata: meta,
		fullVerification: opts.FullVerification, retainBinding: opts.RetainBinding,
	}
	runs, err := collectHistory(ctx, hctx, func(outcome runRead) error {
		if outcome.err != nil {
			return outcome.err
		}
		return evidence.NewEvidenceError(outcome.code)
	})
	if err != nil {
		return nil, err
	}
	return buildBatchHistoryResult(resolved, meta, runs, []map[string]any{}), nil
}

// HistoryDiagnostics collects ordered verified runs and per-run rejection diagnostics
// without failing fast on individual runs, matching runtime/history_read.py:history_diagnostics.
// Omitting opts defaults to FullVerification=true; RetainBinding is always enabled.
func HistoryDiagnostics(ctx context.Context, batchRoot string, frozen *config.FrozenPlan, opts ...BatchHistoryOptions) (*BatchHistoryResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if frozen == nil || frozen.Plan == nil {
		return nil, evidence.NewEvidenceError("invalid_frozen_plan")
	}
	fullVer := true
	if len(opts) > 0 {
		fullVer = opts[0].FullVerification
	}
	resolved, err := resolveBatchPath(batchRoot)
	if err != nil {
		return nil, err
	}
	meta, err := historyScope(resolved)
	if err != nil {
		return nil, err
	}
	hctx := historyContext{
		root: resolved, plan: frozen.Plan, loaded: frozen.Workloads, metadata: meta,
		fullVerification: fullVer, retainBinding: true,
	}
	diagnostics := []map[string]any{}
	runs, err := collectHistory(ctx, hctx, func(outcome runRead) error {
		diagnostics = append(diagnostics, diagnosticEntry(outcome))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return buildBatchHistoryResult(resolved, meta, runs, diagnostics), nil
}

// VerifyBatch performs full offline verification of a batch directory,
// matching cli/src/inferyard/application/verification.py:_verify_batch.
func VerifyBatch(ctx context.Context, batchRoot string) (map[string]any, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	resolved, err := resolveBatchPath(batchRoot)
	if err != nil {
		return nil, false, err
	}
	planFile, err := evidence.LocalFile(resolved, "frozen-plan/plan.json")
	if err != nil {
		return nil, false, err
	}
	frozen, err := config.ReadFrozenPlan(planFile)
	if err != nil {
		return nil, false, err
	}
	batchFile, err := evidence.LocalFile(resolved, "batch.json")
	if err != nil {
		return nil, false, err
	}
	meta, err := evidence.ReadJSONObject(batchFile)
	if err != nil {
		return nil, false, err
	}
	if err := evidence.ValidateBatchEnvelope(meta, asString(frozen.Plan["plan_sha256"])); err != nil {
		return nil, false, err
	}
	if _, err := evidence.LocalFile(resolved, "runs"); err != nil {
		return nil, false, err
	}
	hist, err := BatchHistory(ctx, resolved, frozen, BatchHistoryOptions{FullVerification: true})
	if err != nil {
		return nil, false, err
	}
	trials := make([]map[string]any, 0, len(hist.Runs))
	seenTrials := make(map[string]bool, len(hist.Runs))
	allVerified, allComplete := len(hist.Runs) > 0, true
	for _, r := range hist.Runs {
		row := rawTrialVerifyDoc(r.Trial, r.Trial.ManifestSealed)
		trials = append(trials, row)
		seenTrials[asString(r.Trial.Run["trial_id"])] = true
		allVerified = allVerified && asBool(row["verified"])
		allComplete = allComplete && asString(row["execution_completeness"]) == "complete"
	}
	planTrials := asMapSlice(frozen.Plan["trials"])
	missing := []string{}
	for _, t := range planTrials {
		if tid := asString(t["trial_id"]); !seenTrials[tid] {
			missing = append(missing, tid)
		}
	}
	slices.Sort(missing)
	execComp := "incomplete"
	if len(missing) == 0 && allComplete {
		execComp = "complete"
	}
	return map[string]any{
		"verified": allVerified, "sealed": false, "integrity": "frozen_inputs_and_trial_seals",
		"semantic_validation": true, "execution_completeness": execComp,
		"trials": trials, "planned_trials": len(planTrials), "missing_trials": missing,
	}, allVerified, nil
}

func rawTrialVerifyDoc(td *TrialData, sealed bool) map[string]any {
	integrity := "unsealed"
	if sealed {
		integrity = "sealed"
	}
	return map[string]any{
		"verified": sealed, "sealed": sealed, "integrity": integrity,
		"semantic_validation": true, "execution_completeness": td.Summary["completeness"],
		"stop_reason": td.Summary["stop_reason"], "run_id": td.Run["run_id"],
		"summary": td.Summary, "requests": nonNilMapSlice(td.Requests),
	}
}

func buildBatchHistoryResult(root string, meta map[string]any, runs []*BatchRun, diagnostics []map[string]any) *BatchHistoryResult {
	if runs == nil {
		runs = []*BatchRun{}
	}
	trials := make([]*TrialData, len(runs))
	for i, r := range runs {
		trials[i] = r.Trial
	}
	if diagnostics == nil {
		diagnostics = []map[string]any{}
	}
	return &BatchHistoryResult{Root: root, Metadata: meta, Runs: runs, Trials: trials, Diagnostics: diagnostics}
}

func historyScope(root string) (map[string]any, error) {
	batchFile, err := evidence.LocalFile(root, "batch.json")
	if err != nil {
		return nil, err
	}
	meta, err := evidence.ReadJSONObject(batchFile)
	if err != nil {
		return nil, err
	}
	return meta, evidence.ValidateBatchEnvelope(meta, "")
}

func resolveBatchPath(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	var tail []string
	for cur := filepath.Clean(abs); ; {
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		tail = append([]string{filepath.Base(cur)}, tail...)
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(filepath.Join(append([]string{filepath.Clean(resolved)}, tail...)...)), nil
		}
	}
}

func argsWithoutEndpoint(args []string) []string {
	result := make([]string, 0, len(args))
	for i := 0; i < len(args); {
		if args[i] == "--host" || args[i] == "--port" || args[i] == "-p" {
			i += 2
			continue
		}
		if !strings.HasPrefix(args[i], "--host=") && !strings.HasPrefix(args[i], "--port=") && !strings.HasPrefix(args[i], "-p=") {
			result = append(result, args[i])
		}
		i++
	}
	return result
}

func deepCopyAny(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = deepCopyAny(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = deepCopyAny(val)
		}
		return out
	case []string:
		return append([]string(nil), x...)
	case []map[string]any:
		out := make([]map[string]any, len(x))
		for i, val := range x {
			out[i] = deepCopyAny(val).(map[string]any)
		}
		return out
	default:
		return v
	}
}

func isRegularDirNoSymlink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&os.ModeSymlink == 0 && info.IsDir()
}

func validateRunDocument(run map[string]any) error {
	if err := validateCSRunCore(run); err != nil {
		return err
	}
	for k := range run {
		if !runAllowedKeys[k] {
			return &ContractError{Field: "run", Reason: "unknown field"}
		}
	}
	execMode, okEM := run["execution_mode"].(string)
	toolVer, okTV := run["tool_version"].(string)
	_, okDiag := run["diagnostic"].(bool)
	_, hasRel := run["relation"]
	_, hasParent := run["parent_run_id"]
	resumedSlice, okResumed := toAnySlice(run["resumed_case_ids"])
	if !okEM || (execMode != "single" && execMode != "experiment") || !okTV || toolVer == "" ||
		!okDiag || !hasRel || !hasParent || !okResumed {
		return &ContractError{Field: "run", Reason: "invalid run document"}
	}
	if slices.ContainsFunc(resumedSlice, func(v any) bool { return !isCSID(v) }) {
		return &ContractError{Field: "run.resumed_case_ids", Reason: "invalid identifier"}
	}
	if run["parent_run_id"] != nil && !isCSID(run["parent_run_id"]) {
		return &ContractError{Field: "run.parent_run_id", Reason: "invalid identifier"}
	}
	srcVal, hasSrc := run["tool_source_sha256"]
	implVal, hasImpl := run["implementation_identity"]
	if (!hasSrc && !hasImpl) || (hasSrc && !IsHex(srcVal, 64)) || (hasImpl && asMap(implVal) == nil) {
		return &ContractError{Field: "run", Reason: "invalid provenance identity"}
	}
	return nil
}

func validateSelectionDocument(sel map[string]any) error {
	if sel == nil || len(sel) != len(selectionAllowedKeys) {
		return &ContractError{Field: "selection", Reason: "invalid selection document"}
	}
	for k := range sel {
		if !selectionAllowedKeys[k] {
			return &ContractError{Field: "selection", Reason: "unknown field"}
		}
	}
	if err := checkSchemaV3(sel, "selection"); err != nil {
		return err
	}
	if !isCSID(sel["run_id"]) || !isCSID(sel["trial_id"]) ||
		!IsHex(sel["scorer_sha256"], 64) || !IsHex(sel["config_sha256"], 64) || !IsHex(sel["bundle_sha256"], 64) ||
		(sel["parent_events_sha256"] != nil && !IsHex(sel["parent_events_sha256"], 64)) {
		return &ContractError{Field: "selection", Reason: "invalid selection identity"}
	}
	rawIDs, ok := toAnySlice(sel["case_ids"])
	if !ok || len(rawIDs) == 0 || slices.ContainsFunc(rawIDs, func(v any) bool { return !isCSID(v) }) || hasDupStrings(stringSlice(rawIDs)) {
		return &ContractError{Field: "selection.case_ids", Reason: "invalid case_ids"}
	}
	return nil
}

func diagnosticEntry(outcome runRead) map[string]any {
	reason := outcome.classification
	if reason == "" {
		reason = outcome.code
	}
	if !rejectionClassifications[reason] {
		reason = ComparisonHistoryIdentityError
	}
	var trialID, runID, errObj, detail any
	if outcome.hasTrialID {
		trialID = outcome.trialID
	}
	if outcome.hasRunID {
		runID = outcome.runID
	}
	if outcome.err != nil {
		errObj = map[string]any{"type": pythonErrorTypeName(outcome.err), "reason": outcome.err.Error()}
	}
	if outcome.detail != "" {
		detail = outcome.detail
	} else if outcome.code != "" {
		detail = outcome.code
	}
	return map[string]any{
		"reason": reason, "path": outcome.path, "trial_id": trialID, "run_id": runID, "error": errObj, "detail": detail,
	}
}

func pythonErrorTypeName(err error) string {
	var (
		ev1  *evidence.EvidenceError
		ev2  *EvidenceError
		ce   *ContractError
		ufe1 *evidence.UnsupportedFormatError
		ufe2 *UnsupportedFormatError
		pe   *os.PathError
	)
	switch {
	case errors.As(err, &ev1), errors.As(err, &ev2):
		return "EvidenceError"
	case errors.As(err, &ce):
		return "ContractError"
	case errors.As(err, &ufe1), errors.As(err, &ufe2):
		return "UnsupportedFormat"
	case errors.Is(err, os.ErrNotExist):
		return "FileNotFoundError"
	case errors.As(err, &pe):
		return "OSError"
	default:
		return "EvidenceError"
	}
}

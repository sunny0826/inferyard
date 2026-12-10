package analysis

import (
	"context"
	"os"
	"path/filepath"
	"slices"

	"inferyard/internal/config"
	"inferyard/internal/evidence"
)

type historyContext struct {
	root             string
	plan             map[string]any
	loaded           map[string]*config.LoadedConfig
	metadata         map[string]any
	fullVerification bool
	retainBinding    bool
}

type runRead struct {
	path, code, trialID, runID, classification, detail string
	hasTrialID, hasRunID                               bool
	data                                               *BatchRun
	err                                                error
}

type runIdentity struct {
	path, runID, trialID string
	hasRunID, hasTrialID bool
}

type collectState struct {
	byID               map[string]*BatchRun
	groups             map[string][]*BatchRun
	trialOrder         []string
	plannedTrials      map[string]map[string]any
	onError            func(runRead) error
	reportedDuplicates map[string]bool
	seen               map[string]runIdentity
}

func rejectedRead(path, code string, run map[string]any, classification, detail string) runRead {
	r := runRead{path: path, code: code, classification: classification, detail: detail}
	if r.classification == "" {
		r.classification = code
	}
	if r.detail == "" {
		r.detail = code
	}
	if run != nil {
		if tid, ok := run["trial_id"].(string); ok {
			r.trialID, r.hasTrialID = tid, true
		}
		if rid, ok := run["run_id"].(string); ok {
			r.runID, r.hasRunID = rid, true
		}
	}
	return r
}

func identityClassification(run, plan map[string]any, planned map[string]map[string]any) (string, string) {
	if _, ok := planned[asString(run["trial_id"])]; !ok {
		return ComparisonUnplannedTrial, ""
	}
	exp := asMap(plan["experiment"])
	if run["plan_sha256"] != plan["plan_sha256"] ||
		run["experiment_id"] != exp["experiment_id"] ||
		!deepEqualJSON(run["definition_versions"], exp["definition_versions"]) {
		return ComparisonRunPlanMismatch, ComparisonRunPlanMismatch
	}
	return "", ""
}

func failureIdentity(path string, plan map[string]any, planned map[string]map[string]any) *runRead {
	resolved, err := resolveBatchPath(path)
	if err != nil {
		return nil
	}
	ev, err := evidence.LoadTrialEvidence(resolved, evidence.LoadOptions{AllowUnsealed: true, Projection: true})
	if err != nil || ev.LayoutVersion() != evidence.LayoutVersionV2 {
		return nil
	}
	run, err := ev.Input("run")
	if err != nil || run == nil {
		return nil
	}
	if _, err := ev.Input("selection"); err != nil {
		return nil
	}
	cls, detail := identityClassification(run, plan, planned)
	reason := cls
	if reason == "" {
		reason = ComparisonHistoryIdentityError
	}
	out := rejectedRead(path, reason, run, reason, detail)
	return &out
}

func loadBatchRun(path string, hctx historyContext) (*TrialData, error) {
	var td *TrialData
	var err error
	if hctx.fullVerification {
		td, err = ReadTrial(path, ReadTrialOptions{AllowUnsealed: true})
	} else {
		td, err = ReadRunProjection(path)
	}
	if err != nil {
		return nil, err
	}
	if validateRunDocument(td.Run) != nil || validateSelectionDocument(td.Selection) != nil {
		return nil, evidence.NewEvidenceError("invalid_trial_input")
	}
	return td, nil
}

func identityCode(td *TrialData, hctx historyContext, planned map[string]map[string]any) string {
	run, exp := td.Run, asMap(hctx.plan["experiment"])
	if hctx.metadata["plan_sha256"] != hctx.plan["plan_sha256"] {
		return "batch_plan_identity_mismatch"
	}
	if run["plan_sha256"] != hctx.plan["plan_sha256"] ||
		run["experiment_id"] != exp["experiment_id"] ||
		!deepEqualJSON(run["definition_versions"], exp["definition_versions"]) ||
		planned[asString(run["trial_id"])] == nil {
		return "batch_run_identity_mismatch"
	}
	if asBool(run["diagnostic"]) != asBool(hctx.metadata["diagnostic"]) {
		return "batch_diagnostic_mode_changed"
	}
	return ""
}

func checkServiceBinding(path string, td *TrialData, hctx historyContext) (map[string]any, bool, string, error) {
	ev := td.Evidence
	if ev == nil || !hctx.fullVerification {
		var err error
		if ev, err = evidence.LoadTrialEvidence(path, evidence.LoadOptions{AllowUnsealed: true, Projection: true}); err != nil {
			return nil, false, "", err
		}
	}
	binding, err := ev.Observation("service_binding", "prepare", "")
	if err != nil {
		return nil, false, "", err
	}
	if binding != nil {
		if !deepEqualJSON(binding["effective_endpoint"], td.Config["endpoint"]) {
			return binding, false, "service_binding_differs_from_execution", nil
		}
		ref, err := ev.ObservationRef("service_binding", "prepare", "")
		if err != nil {
			return nil, false, "", err
		}
		if ev.Manifest() == nil {
			return binding, false, "", nil
		}
		if ref == nil || asMap(ev.Manifest()["files"])[asString(ref["path"])] == nil {
			return binding, false, "service_binding_not_sealed", nil
		}
		var verifyEv *evidence.TrialEvidence
		if hctx.fullVerification && !ev.Projection() {
			verifyEv = ev
		}
		if err := evidence.VerifyReference(path, ref, verifyEv); err != nil {
			return nil, false, "", err
		}
		return binding, true, "", nil
	}
	executed, _ := strictInt(asMap(td.Summary["counts"])["executed"])
	if executed != 0 || ev.Manifest() != nil {
		return nil, false, "service_binding_missing", nil
	}
	return nil, false, "", nil
}

func matchesFrozenInputs(td *TrialData, planned map[string]map[string]any, loaded map[string]*config.LoadedConfig) bool {
	trial := planned[asString(td.Run["trial_id"])]
	if trial == nil {
		return false
	}
	base := loaded[asString(trial["workload_id"])]
	return base != nil &&
		deepEqualJSON(ImmutableConfig(td.Config), ImmutableConfig(base.Config)) &&
		deepEqualJSON(td.Bundle, base.Bundle)
}

func readBatchRun(path string, hctx historyContext, planned map[string]map[string]any) (runRead, error) {
	if !isRegularDirNoSymlink(path) {
		return rejectedRead(path, "unexpected_batch_entry", nil, "", ""), nil
	}
	td, err := loadBatchRun(path, hctx)
	if err != nil {
		return runRead{}, err
	}
	run := td.Run
	if code := identityCode(td, hctx, planned); code != "" {
		cls, detail := identityClassification(run, hctx.plan, planned)
		return rejectedRead(path, code, run, cls, detail), nil
	}
	binding, sealed, code, err := checkServiceBinding(path, td, hctx)
	if err != nil {
		return runRead{}, err
	}
	if code != "" {
		return rejectedRead(path, code, run, "", ""), nil
	}
	if !matchesFrozenInputs(td, planned, hctx.loaded) {
		return rejectedRead(path, "batch_frozen_inputs_changed", run, "", ""), nil
	}
	rec := &BatchRun{Path: path, Trial: td}
	if hctx.retainBinding {
		if sealed {
			rec.ServiceBinding = binding
		}
		rec.ServiceBindingSealed = sealed
	}
	return runRead{path: path, data: rec}, nil
}

func registerIdentity(state *collectState, ident runIdentity) (bool, error) {
	if !ident.hasRunID {
		return false, nil
	}
	prev, exists := state.seen[ident.runID]
	if !exists {
		state.seen[ident.runID] = ident
		return false, nil
	}
	report := []runIdentity{ident}
	if !state.reportedDuplicates[ident.runID] {
		state.reportedDuplicates[ident.runID] = true
		report = []runIdentity{prev, ident}
	}
	for _, item := range report {
		runMap := map[string]any{"run_id": item.runID}
		if item.hasTrialID {
			runMap["trial_id"] = item.trialID
		}
		if err := state.onError(rejectedRead(item.path, "batch_run_identity_mismatch", runMap, ComparisonDuplicateAttempt, "duplicate_run_id")); err != nil {
			return true, err
		}
	}
	return true, nil
}

func collectRun(path string, hctx historyContext, state *collectState) error {
	outcome, err := readBatchRun(path, hctx, state.plannedTrials)
	if err != nil {
		ident := failureIdentity(path, hctx.plan, state.plannedTrials)
		if ident == nil {
			return state.onError(runRead{path: path, err: err})
		}
		detail := ident.detail
		if ident.classification == ComparisonHistoryIdentityError && err.Error() != "" {
			detail = err.Error()
		}
		if _, rErr := registerIdentity(state, runIdentity{path, ident.runID, ident.trialID, ident.hasRunID, ident.hasTrialID}); rErr != nil {
			return rErr
		}
		return state.onError(runRead{
			path: path, code: ident.code, err: err, trialID: ident.trialID, hasTrialID: ident.hasTrialID,
			runID: ident.runID, hasRunID: ident.hasRunID, classification: ident.classification, detail: detail,
		})
	}
	if outcome.code != "" || outcome.err != nil {
		if _, rErr := registerIdentity(state, runIdentity{outcome.path, outcome.runID, outcome.trialID, outcome.hasRunID, outcome.hasTrialID}); rErr != nil {
			return rErr
		}
		return state.onError(outcome)
	}
	if outcome.data == nil {
		return state.onError(runRead{path: path, err: evidence.NewEvidenceError("invalid_run_projection")})
	}
	run := outcome.data.Trial.Run
	rid, tid := asString(run["run_id"]), asString(run["trial_id"])
	dup, rErr := registerIdentity(state, runIdentity{path, rid, tid, true, true})
	if rErr != nil {
		return rErr
	}
	if !dup {
		state.byID[rid] = outcome.data
		state.groups[tid] = append(state.groups[tid], outcome.data)
	}
	return nil
}

func resumeParentCode(tid string, current *BatchRun, byID map[string]*BatchRun) string {
	run := current.Trial.Run
	if run["parent_run_id"] == nil {
		return ""
	}
	parent := byID[asString(run["parent_run_id"])]
	if parent == nil || !parent.Trial.HasEventsSHA256 || asString(current.Trial.Selection["parent_events_sha256"]) != parent.Trial.EventsSHA256 {
		return "parent_events_changed_or_missing"
	}
	if asString(run["relation"]) != "resume" {
		return ""
	}
	expected := []string{}
	for _, req := range parent.Trial.Requests {
		if asString(req["execution_state"]) == "not_executed" {
			expected = append(expected, asString(req["case_id"]))
		}
	}
	if asString(parent.Trial.Run["trial_id"]) != tid || !slices.Equal(stringSlice(current.Trial.Selection["case_ids"]), expected) {
		return "resume_replaces_attempted_cases"
	}
	return ""
}

func orderedGroup(tid string, group []*BatchRun, byID map[string]*BatchRun) ([]*BatchRun, string) {
	roots := []*BatchRun{}
	for _, d := range group {
		if asString(d.Trial.Run["relation"]) != "resume" {
			roots = append(roots, d)
		}
	}
	if len(roots) != 1 {
		return nil, "trial_history_has_multiple_or_missing_roots"
	}
	ordered, visited, current := make([]*BatchRun, 0, len(group)), make(map[string]bool, len(group)), roots[0]
	for current != nil {
		rid := asString(current.Trial.Run["run_id"])
		if visited[rid] {
			return nil, "cyclic_resume_history"
		}
		visited[rid] = true
		if code := resumeParentCode(tid, current, byID); code != "" {
			return nil, code
		}
		children := []*BatchRun{}
		for _, d := range group {
			if d.Trial.Run["parent_run_id"] != nil && asString(d.Trial.Run["parent_run_id"]) == rid {
				children = append(children, d)
			}
		}
		if len(children) > 1 {
			return nil, "branched_resume_history"
		}
		ordered = append(ordered, current)
		if len(children) == 1 {
			current = children[0]
		} else {
			current = nil
		}
	}
	if len(visited) != len(group) {
		return nil, "disconnected_resume_history"
	}
	return ordered, ""
}

func collectHistory(ctx context.Context, hctx historyContext, onError func(runRead) error) ([]*BatchRun, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	runsDir, err := evidence.LocalFile(hctx.root, "runs")
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		return nil, err
	}
	planTrials := asMapSlice(hctx.plan["trials"])
	state := &collectState{
		byID: map[string]*BatchRun{}, groups: make(map[string][]*BatchRun, len(planTrials)),
		trialOrder: make([]string, 0, len(planTrials)), plannedTrials: make(map[string]map[string]any, len(planTrials)),
		onError: onError, reportedDuplicates: map[string]bool{}, seen: map[string]runIdentity{},
	}
	for _, t := range planTrials {
		tid := asString(t["trial_id"])
		state.trialOrder = append(state.trialOrder, tid)
		state.plannedTrials[tid] = t
	}
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := collectRun(filepath.Join(runsDir, e.Name()), hctx, state); err != nil {
			return nil, err
		}
	}
	ordered := []*BatchRun{}
	for _, tid := range state.trialOrder {
		group := state.groups[tid]
		if len(group) == 0 {
			continue
		}
		groupOrdered, code := orderedGroup(tid, group, state.byID)
		if code == "" {
			ordered = append(ordered, groupOrdered...)
			continue
		}
		cls := ComparisonHistoryIdentityError
		if code == "trial_history_has_multiple_or_missing_roots" {
			cls = ComparisonDuplicateAttempt
		}
		if err := onError(runRead{
			path: group[0].Path, code: code, trialID: tid, hasTrialID: true,
			runID: asString(group[0].Trial.Run["run_id"]), hasRunID: true, classification: cls, detail: code,
		}); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

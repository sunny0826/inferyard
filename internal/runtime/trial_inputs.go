package runtime

import (
	"os"
	"slices"
	"unicode/utf8"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/embedded"
	"inferyard/internal/evidence"
	"inferyard/internal/redaction"
	"inferyard/internal/scoring"
)

var runtimeToolVersion = embedded.ToolVersion()

type configSourceSpec struct {
	data          []byte
	mediaType     string
	missingReason string
}

type openedTrialStore struct {
	journal          *evidence.TrialJournal
	trial            map[string]any
	workload         map[string]any
	selected         []string
	durationProtocol map[string]any
	strictOutput     bool
	cacheProtocol    string
	scorerSHA256     string
	redactor         *redaction.Redactor
}

func resolveSecret(cfg map[string]any) (string, error) {
	ep := asMap(cfg["endpoint"])
	keyName := asString(ep["api_key_env"])
	if keyName == "" {
		return "", nil
	}
	secret := os.Getenv(keyName)
	if secret == "" {
		return "", &evidence.PreflightError{Code: "credential_reference_unavailable"}
	}
	return secret, nil
}

func readConfigurationSource(loaded *config.LoadedConfig) (configSourceSpec, error) {
	if loaded == nil {
		return configSourceSpec{missingReason: "not_persisted"}, nil
	}
	if loaded.SourceData != nil {
		if loaded.SourceMediaType != "application/toml" && loaded.SourceMediaType != "application/json" {
			return configSourceSpec{}, &evidence.PreflightError{Code: "configuration_source_media_type_invalid"}
		}
		if !utf8.Valid(loaded.SourceData) {
			return configSourceSpec{}, &evidence.PreflightError{Code: "configuration_source_utf8_invalid"}
		}
		return configSourceSpec{data: loaded.SourceData, mediaType: loaded.SourceMediaType}, nil
	}
	reason := loaded.SourceMissingReason
	if reason == "" {
		reason = "not_persisted"
	}
	return configSourceSpec{missingReason: reason}, nil
}

func trialFor(plan map[string]any, trialID string) (map[string]any, error) {
	if plan == nil {
		return nil, evidence.NewEvidenceError("trial_not_in_plan")
	}
	for _, t := range asMapSlice(plan["trials"]) {
		if asString(t["trial_id"]) == trialID {
			return t, nil
		}
	}
	return nil, evidence.NewEvidenceError("trial_not_in_plan")
}

func trialInputs(
	plan map[string]any,
	trialID string,
	cfg map[string]any,
	bundle map[string]any,
	resumeCaseIDs []string,
	parent *analysis.TrialData,
	rerunParent *analysis.TrialData,
) (map[string]any, map[string]any, error) {
	if rerunParent != nil && (parent != nil || len(resumeCaseIDs) > 0) {
		return nil, nil, evidence.NewEvidenceError("rerun_parent_conflicts_with_trial_parent")
	}
	trial, err := trialFor(plan, trialID)
	if err != nil {
		return nil, nil, err
	}
	if err := config.ValidateRuntimeConfig(cfg); err != nil {
		return nil, nil, err
	}
	if err := config.RequireBundleReview(bundle); err != nil {
		return nil, nil, err
	}
	wid := asString(trial["workload_id"])
	var workload map[string]any
	for _, w := range asMapSlice(asMap(plan["experiment"])["workloads"]) {
		if asString(w["workload_id"]) == wid {
			workload = w
			break
		}
	}
	if workload == nil {
		return nil, nil, evidence.NewEvidenceError("trial_not_in_plan")
	}
	if asString(asMap(workload["protocol"])["kind"]) == "duration" && len(resumeCaseIDs) > 0 {
		return nil, nil, evidence.NewEvidenceError("duration_resume_requires_new_window")
	}
	return trial, workload, nil
}

func validateTrialSelection(
	plan, trial, bundle map[string]any,
	trialID string,
	resumeCaseIDs []string,
	parent *analysis.TrialData,
) ([]string, error) {
	caseOrder := toStringSlice(trial["case_order"])
	selected := caseOrder
	if len(resumeCaseIDs) > 0 {
		selected = append([]string(nil), resumeCaseIDs...)
	}
	if len(selected) == 0 || hasDup(selected) {
		return nil, evidence.NewEvidenceError("invalid_trial_selection")
	}
	selSet := make(map[string]bool, len(selected))
	for _, cid := range selected {
		selSet[cid] = true
	}
	ordered := make([]string, 0, len(selected))
	for _, cid := range caseOrder {
		if selSet[cid] {
			ordered = append(ordered, cid)
		}
	}
	if !slices.Equal(selected, ordered) {
		return nil, evidence.NewEvidenceError("selection_changes_frozen_order")
	}
	bundleCases := map[string]bool{}
	for _, c := range asMapSlice(bundle["cases"]) {
		bundleCases[asString(c["case_id"])] = true
	}
	for _, cid := range selected {
		if !bundleCases[cid] {
			return nil, evidence.NewEvidenceError("selection_case_absent")
		}
	}
	if len(resumeCaseIDs) > 0 && parent == nil {
		return nil, evidence.NewEvidenceError("resume_requires_parent_evidence")
	}
	if parent != nil && asString(parent.Run["plan_sha256"]) != asString(plan["plan_sha256"]) {
		return nil, evidence.NewEvidenceError("parent_plan_mismatch")
	}
	if len(resumeCaseIDs) > 0 {
		if asString(parent.Run["trial_id"]) != trialID {
			return nil, evidence.NewEvidenceError("resume_trial_mismatch")
		}
		var unexecuted []string
		for _, req := range parent.Requests {
			if asString(req["execution_state"]) == "not_executed" {
				unexecuted = append(unexecuted, asString(req["case_id"]))
			}
		}
		if !slices.Equal(selected, unexecuted) {
			return nil, evidence.NewEvidenceError("resume_must_select_all_and_only_unexecuted")
		}
	} else if parent != nil {
		prev, err := trialFor(plan, asString(parent.Run["trial_id"]))
		if err != nil {
			return nil, err
		}
		prevRep, _ := strictInt64(prev["repeat_index"])
		curRep, _ := strictInt64(trial["repeat_index"])
		if asString(prev["workload_id"]) != asString(trial["workload_id"]) || prevRep+1 != curRep {
			return nil, evidence.NewEvidenceError("repeat_parent_mismatch")
		}
	}
	return selected, nil
}

type openStoreParams struct {
	outputRoot     string
	plan           map[string]any
	trialID        string
	cfg            map[string]any
	bundle         map[string]any
	secret         string
	parent         *analysis.TrialData
	rerunParent    *analysis.TrialData
	resumeCaseIDs  []string
	diagnostic     bool
	kind           string
	executionMode  string
	scoringCtx     *scoring.Context
	sourceIdentity string
	configSource   configSourceSpec
	liveEvents     *evidence.LiveEventEmitter
	clockNS        func() int64
}

func openTrialStore(p openStoreParams) (*openedTrialStore, error) {
	trial, workload, err := trialInputs(p.plan, p.trialID, p.cfg, p.bundle, p.resumeCaseIDs, p.parent, p.rerunParent)
	if err != nil {
		return nil, err
	}
	selected, err := validateTrialSelection(p.plan, trial, p.bundle, p.trialID, p.resumeCaseIDs, p.parent)
	if err != nil {
		return nil, err
	}
	red := redaction.NewRedactor(p.secret)
	if red.ContainsSecret(p.cfg) || red.ContainsSecret(p.bundle) {
		return nil, evidence.NewEvidenceError("sensitive_frozen_input")
	}
	sctx := p.scoringCtx
	if sctx == nil {
		sctx = scoring.NewContext()
	}
	scorerSHA, err := sctx.Identity("")
	if err != nil {
		return nil, err
	}
	sourceID := p.sourceIdentity
	if sourceID == "" {
		sourceID = defaultToolSourceID()
	}
	kind := p.kind
	if kind == "" {
		kind = "run"
	}
	execMode := p.executionMode
	if execMode == "" {
		execMode = "experiment"
	}
	ancestor := p.parent
	if ancestor == nil {
		ancestor = p.rerunParent
	}
	relation := "initial"
	switch {
	case p.rerunParent != nil:
		relation = "rerun"
	case len(p.resumeCaseIDs) > 0:
		relation = "resume"
	case p.parent != nil:
		relation = "repeat"
	}
	var parentRunID, parentEventsSHA any
	if ancestor != nil {
		parentRunID = ancestor.Run["run_id"]
		if ancestor.HasEventsSHA256 {
			parentEventsSHA = ancestor.EventsSHA256
		}
	}
	resumedAny := make([]any, len(p.resumeCaseIDs))
	for i, cid := range p.resumeCaseIDs {
		resumedAny[i] = cid
	}
	selAny := make([]any, len(selected))
	for i, cid := range selected {
		selAny[i] = cid
	}
	exp := asMap(p.plan["experiment"])
	runMeta := map[string]any{
		"kind": kind, "execution_mode": execMode, "origin": "measured",
		"schema_version": int64(evidence.SchemaVersion), "experiment_id": exp["experiment_id"],
		"trial_id": p.trialID, "plan_sha256": p.plan["plan_sha256"],
		"parent_run_id": parentRunID, "relation": relation,
		"tool_version": runtimeToolVersion, "tool_source_sha256": sourceID,
		"definition_versions": exp["definition_versions"], "resumed_case_ids": resumedAny,
		"diagnostic": p.diagnostic,
	}
	selection := map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "trial_id": p.trialID,
		"case_ids": selAny, "scorer_sha256": scorerSHA, "parent_events_sha256": parentEventsSHA,
	}
	j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: p.outputRoot, RunMeta: runMeta, Plan: p.plan, Selection: selection,
		Config: p.cfg, Bundle: p.bundle, ConfigSourceBytes: p.configSource.data,
		ConfigSourceMediaType: p.configSource.mediaType, ConfigSourceMissingReason: p.configSource.missingReason,
		Redactor: red, LiveEvents: p.liveEvents, MonotonicNS: p.clockNS,
	})
	if err != nil {
		return nil, err
	}
	var durProto map[string]any
	if proto := asMap(workload["protocol"]); asString(proto["kind"]) == "duration" {
		durProto = proto
	}
	return &openedTrialStore{
		journal: j, trial: trial, workload: workload, selected: selected,
		durationProtocol: durProto, strictOutput: evidence.FixedOutputEnabled(workload),
		cacheProtocol: asString(workload["cache_protocol"]), scorerSHA256: scorerSHA, redactor: red,
	}, nil
}

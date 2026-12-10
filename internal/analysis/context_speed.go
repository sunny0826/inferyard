package analysis

import (
	"context"
	"path/filepath"

	"inferyard/internal/evidence"
)

var csGenKeys = []string{"seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens"}

// ProjectContextSpeed projects verified context-speed trials into a canonical context_speed_result.v1
// document, matching cli/src/inferyard/analysis/context_speed.py:project.
func ProjectContextSpeed(ctx context.Context, inputs *ContextSpeedInputs) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if inputs == nil || inputs.Plan == nil {
		return nil, evidence.NewEvidenceError("context_speed_inputs_missing")
	}
	plan := inputs.Plan
	workloads := asMapSlice(asMap(plan["experiment"])["workloads"])
	if len(workloads) == 0 {
		return nil, evidence.NewEvidenceError("context_speed_workload_missing")
	}
	workload := workloads[0]
	loaded := inputs.Workloads[asString(workload["workload_id"])]
	if loaded == nil {
		return nil, evidence.NewEvidenceError("context_speed_workload_missing")
	}
	cfg, bundle := loaded.Config, loaded.Bundle
	contextSize, _ := strictInt(asMap(cfg["conditions"])["context_size"])

	byTrial := make(map[string]*BatchRun, len(inputs.Runs))
	runsByID := make(map[string]map[string]any, len(inputs.Runs))
	for _, r := range inputs.Runs {
		byTrial[asString(r.Trial.Run["trial_id"])] = r
		runsByID[asString(r.Trial.Run["run_id"])] = r.Trial.Run
	}

	planTrials := asMapSlice(plan["trials"])
	samples := make([]map[string]any, 0, len(planTrials))
	stateCounts, validCount := map[string]int{}, 0
	for _, trial := range planTrials {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var item map[string]any
		var err error
		if run := byTrial[asString(trial["trial_id"])]; run != nil {
			if item, err = buildContextSpeedSample(inputs.Root, trial, run); err != nil {
				return nil, err
			}
		} else {
			item = emptyContextSpeedSample(trial)
		}
		meas := asMap(item["measurement"])
		combined := dedupeStrings(append(stringSlice(meas["reasons"]), ContextSpeedSampleReasons(item, int(contextSize))...))
		meas["valid"], meas["reasons"] = len(combined) == 0, combined
		if len(combined) == 0 {
			validCount++
		}
		stateCounts[asString(item["execution_state"])]++
		samples = append(samples, item)
	}

	aggReasons := ContextSpeedAggregateReasons(samples)
	var summary any
	if len(aggReasons) == 0 {
		summary = buildContextSpeedSummary(samples)
	}
	sourceDoc, err := buildContextSpeedSource(inputs.Root, plan, workload)
	if err != nil {
		return nil, err
	}
	execStop := csValue(nil, "unknown", nil)
	for i := len(samples) - 1; i >= 0; i-- {
		if samples[i]["run"] != nil {
			execStop = asMap(samples[i]["stop_reason"])
			break
		}
	}
	measStatus := "complete"
	if len(aggReasons) > 0 {
		measStatus = "incomplete"
	}
	modelCfg, engCfg := asMap(cfg["model"]), asMap(cfg["engine"])
	result := map[string]any{
		"schema_version": SchemaVersion, "kind": ContextSpeedResultKind, "read_state": "readable", "profile": ContextSpeedProfile,
		"source": sourceDoc,
		"metadata": map[string]any{
			"model":                   map[string]any{"display_name": modelCfg["display_name"], "template_sha256": modelCfg["template_sha256"]},
			"engine":                  map[string]any{"adapter": engCfg["adapter"], "release": engCfg["release"], "binary_sha256": engCfg["binary_sha256"]},
			"bundle":                  map[string]any{"bundle_id": bundle["bundle_id"], "version": bundle["version"]},
			"selected_context_tokens": contextSize,
		},
		"execution": map[string]any{
			"counts": map[string]any{
				"planned": ContextSpeedSampleCount, "completed": stateCounts["completed"], "failed": stateCounts["failed"],
				"cancelled": stateCounts["cancelled"], "invalid": stateCounts["invalid"], "not_executed": stateCounts["not_executed"],
			},
			"stop_reason": execStop,
		},
		"measurement": map[string]any{"status": measStatus, "valid_count": validCount, "reasons": aggReasons},
		"samples":     samples, "summary": summary,
	}
	if err := ValidateContextSpeedResultBindings(result, plan, runsByID); err != nil {
		return nil, err
	}
	return result, nil
}

func buildContextSpeedSample(root string, trial map[string]any, run *BatchRun) (map[string]any, error) {
	reads, err := verifiedContextSpeedTrial(run)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, run.Path)
	if err != nil {
		return nil, err
	}
	prefix, cfg, row := filepath.ToSlash(rel), run.Trial.Config, run.Trial.Requests[0]
	events, _, err := reads.CheckedJSONL("events.jsonl")
	if err != nil {
		return nil, err
	}
	ref := func(reference map[string]any) (map[string]any, error) {
		if reference == nil {
			return nil, nil
		}
		if err := evidence.VerifyReference(run.Path, reference, reads); err != nil {
			return nil, err
		}
		out := shallowCopyMap(reference)
		out["path"] = prefix + "/" + asString(reference["path"])
		return out, nil
	}
	obsRef := func(kind, stage string) (map[string]any, error) {
		r, err := reads.ObservationRef(kind, stage, "")
		if err != nil {
			return nil, err
		}
		return ref(r)
	}
	rawLogRef, err := reads.LogRef("events.jsonl")
	if err != nil {
		return nil, err
	}
	logRef, err := ref(rawLogRef)
	if err != nil {
		return nil, err
	}
	identity, err := reads.Observation("identity", "", "")
	if err != nil {
		return nil, err
	}
	properties, err := reads.Observation("service_properties", "", "")
	if err != nil {
		return nil, err
	}
	identityRefs := []map[string]any{}
	for _, kind := range []string{"identity", "service_properties"} {
		r, err := obsRef(kind, "")
		if err != nil {
			return nil, err
		}
		if r != nil {
			identityRefs = append(identityRefs, r)
		}
	}

	reasons := collectBaseSampleReasons(run.Trial.Run, row)
	identityVerified := verifySampleIdentity(cfg, identity)
	if !identityVerified {
		reasons = append(reasons, "identity_unverified")
	}
	contextSize, _ := strictInt(asMap(cfg["conditions"])["context_size"])
	contextVerified := verifySampleContext(cfg, row, properties, identity, contextSize)

	fixedRefs, paramReasons, err := checkEffectiveParameters(reads, cfg, obsRef)
	if err != nil {
		return nil, err
	}
	reasons = append(reasons, paramReasons...)

	evRes, err := verifySampleEventsAndTiming(trial, run.Trial.Run, row, events, reads, ref, logRef)
	if err != nil {
		return nil, err
	}
	if len(fixedRefs) == 0 {
		for _, r := range []map[string]any{evRes.requestRef, logRef} {
			if r != nil {
				fixedRefs = append(fixedRefs, r)
			}
		}
	}

	tokenRef, err := obsRef("token_budgets", "")
	if err != nil {
		return nil, err
	}
	counts := map[string]map[string]any{}
	if asBool(row["engine_build_verified"]) {
		budgets, err := reads.Observation("token_budgets", "", "")
		if err != nil {
			return nil, err
		}
		if counts, err = BindTokenCounts([]string{asString(row["case_id"])}, budgets, ContextSpeedFixedOutputTokens); err != nil {
			return nil, err
		}
	}
	token := counts[asString(row["case_id"])]
	var actual any
	if token != nil {
		actual = token["actual_input_tokens"]
	}
	if !usageMatchesActual(evRes.usage, actual) {
		reasons = append(reasons, "input_token_mismatch")
	}

	columns := buildSampleColumns(row, evRes.timingObj, contextSize, contextVerified, actual, identityRefs, tokenRef, logRef)
	var cohortID any
	if identityVerified && contextVerified && len(token) > 0 && len(reasons) == 0 {
		cohortID = contextSpeedCohort(cfg, asMap(identity["environment"]), token)
	}
	rawRunRef, err := reads.InputDocumentRef("run")
	if err != nil {
		return nil, err
	}
	runInputRef, err := ref(rawRunRef)
	if err != nil {
		return nil, err
	}
	var manifestSHA any
	if sha, ok := reads.Reads().Hashes()["manifest.json"]; ok {
		manifestSHA = sha
	}
	integrity := "unsealed"
	if reads.Manifest() != nil {
		integrity = "sealed"
	}
	stopRefs := []map[string]any{}
	if logRef != nil {
		stopRefs = append(stopRefs, logRef)
	}
	return map[string]any{
		"trial_id": trial["trial_id"], "repeat_index": normalizeScalar(trial["repeat_index"]), "case_id": row["case_id"],
		"run": map[string]any{
			"path": prefix, "run_id": run.Trial.Run["run_id"], "inputs": anyMapOrNil(runInputRef),
			"manifest_sha256": manifestSHA, "integrity": integrity,
		},
		"request_id": row["request_id"], "execution_state": row["execution_state"], "error_category": row["error_category"],
		"stop_reason": csValue(run.Trial.Summary["stop_reason"], "unknown", stopRefs), "columns": columns,
		"proof": map[string]any{
			"identity": identityRefs, "token_budget": anyMapOrNil(tokenRef),
			"request": anyMapOrNil(evRes.requestRef), "final_timing": anyMapOrNil(evRes.timingObj),
			"fixed_output": nonNilEvidence(fixedRefs),
		},
		"measurement": map[string]any{"valid": false, "reasons": reasons, "cohort_sha256": cohortID},
	}, nil
}

func verifiedContextSpeedTrial(run *BatchRun) (*evidence.TrialEvidence, error) {
	verified, err := ReadTrial(run.Path, ReadTrialOptions{AllowUnsealed: true})
	if err != nil {
		return nil, err
	}
	if !deepEqualJSON(verified.Run, run.Trial.Run) || !deepEqualJSON(verified.Plan, run.Trial.Plan) ||
		!deepEqualJSON(verified.Config, run.Trial.Config) || !deepEqualJSON(verified.Bundle, run.Trial.Bundle) ||
		!deepEqualJSON(verified.Selection, run.Trial.Selection) || verified.HasEventsSHA256 != run.Trial.HasEventsSHA256 ||
		verified.EventsSHA256 != run.Trial.EventsSHA256 || !deepEqualJSON(verified.Requests, run.Trial.Requests) {
		return nil, evidence.NewEvidenceError("context_speed_source_changed_during_read")
	}
	return verified.Evidence, nil
}

func collectBaseSampleReasons(runDoc, row map[string]any) []string {
	reasons := []string{}
	if !asBool(row["engine_build_verified"]) {
		reasons = append(reasons, "engine_build_unverified")
	}
	if asBool(runDoc["diagnostic"]) {
		reasons = append(reasons, "diagnostic_not_formal_measurement")
	}
	compTok, okComp := strictInt(row["completion_tokens"])
	if !okComp || compTok != ContextSpeedFixedOutputTokens || asString(row["raw_finish_reason"]) != "length" ||
		asString(row["token_source"]) != "endpoint.usage" || asString(row["token_scope"]) != "completion_tokens" {
		reasons = append(reasons, "fixed_output_unverified")
	}
	return reasons
}

func verifySampleIdentity(cfg, identity map[string]any) bool {
	if asString(identity["verification"]) != "verified" {
		return false
	}
	files := map[string]any{}
	for _, f := range asMapSlice(identity["files"]) {
		if p, ok := f["path"].(string); ok {
			files[p] = f["sha256"]
		}
	}
	model, engine := asMap(cfg["model"]), asMap(cfg["engine"])
	tp, okTP := model["template_path"].(string)
	td, okTD := model["template_sha256"].(string)
	bp, okBP := engine["binary_path"].(string)
	bd, okBD := engine["binary_sha256"].(string)
	return okTP && okTD && okBP && okBD && files[tp] == td && files[bp] == bd
}

func verifySampleContext(cfg, row, properties, identity map[string]any, contextSize int64) bool {
	if !asBool(row["engine_build_verified"]) || !deepEqualJSON(properties["total_slots"], int64(1)) ||
		!deepEqualJSON(asMap(properties["default_generation_settings"])["n_ctx"], contextSize) {
		return false
	}
	model := asMap(cfg["model"])
	localPath, okLP := model["local_path"].(string)
	if !okLP || asString(properties["model_path"]) != localPath {
		return false
	}
	var tplBinding map[string]any
	if raw := identity["template_identity"]; raw != nil {
		m, ok := raw.(map[string]any)
		if !ok {
			return false
		}
		tplBinding = m
	}
	return MatchesTemplate(model, properties, tplBinding)
}

func checkEffectiveParameters(reads *evidence.TrialEvidence, cfg map[string]any, obsRef func(string, string) (map[string]any, error)) ([]map[string]any, []string, error) {
	fixedRefs, reasons, gen := []map[string]any{}, []string{}, asMap(cfg["generation"])
	for _, stage := range []string{"ordinary", "stream"} {
		has, err := reads.HasObservation("effective_parameters", stage, "")
		if err != nil {
			return nil, nil, err
		}
		if !has {
			continue
		}
		effective, err := reads.Observation("effective_parameters", stage, "")
		if err != nil {
			return nil, nil, err
		}
		item, err := obsRef("effective_parameters", stage)
		if err != nil {
			return nil, nil, err
		}
		if item != nil {
			fixedRefs = append(fixedRefs, item)
		}
		params := asMap(asMap(effective)["parameters"])
		for _, key := range csGenKeys {
			rec := asMap(params[key])
			_, okNum := strictFiniteFloat(rec["effective"])
			if asString(rec["verification"]) != "verified" || !okNum ||
				!deepEqualJSON(rec["effective"], gen[key]) || !deepEqualJSON(rec["requested"], gen[key]) {
				if key == "seed" {
					reasons = append(reasons, "seed_support_unverified")
				} else {
					reasons = append(reasons, "generation_parameters_unverified")
				}
			}
		}
	}
	return fixedRefs, reasons, nil
}

type sampleEventVerification struct {
	requestRef, timingObj map[string]any
	usage                 []map[string]any
}

func verifySampleEventsAndTiming(
	trial, runDoc, row map[string]any, events []map[string]any,
	reads *evidence.TrialEvidence, ref func(map[string]any) (map[string]any, error), logRef map[string]any,
) (sampleEventVerification, error) {
	var starts, finalTimings, usage []map[string]any
	for _, e := range events {
		if !deepEqualJSON(e["request_id"], row["request_id"]) || asString(e["phase"]) != "formal" {
			continue
		}
		switch asString(e["event_type"]) {
		case "request_started":
			starts = append(starts, e)
		case "engine_timings":
			if asBool(asMap(e["data"])["final"]) {
				finalTimings = append(finalTimings, e)
			}
		case "usage":
			usage = append(usage, asMap(e["data"]))
		}
	}
	caseOrder := stringSlice(trial["case_order"])
	if len(starts) != 1 || len(caseOrder) == 0 || asString(asMap(starts[0]["data"])["case_id"]) != caseOrder[0] {
		return sampleEventVerification{}, evidence.NewEvidenceError("context_speed_request_scope_mismatch")
	}
	rawReqRef, err := reads.RequestRef(starts[0])
	if err != nil {
		return sampleEventVerification{}, err
	}
	reqRef, err := ref(rawReqRef)
	if err != nil {
		return sampleEventVerification{}, err
	}
	if reqRef == nil || !deepEqualJSON(asMap(reqRef["member"])["request_id"], row["request_id"]) {
		return sampleEventVerification{}, evidence.NewEvidenceError("context_speed_request_member_required")
	}
	if len(finalTimings) > 1 {
		return sampleEventVerification{}, evidence.NewEvidenceError("context_speed_ambiguous_final_timing")
	}
	var timingObj map[string]any
	if len(finalTimings) == 1 {
		ev := finalTimings[0]
		seq, okSeq := strictInt(ev["seq"])
		if !okSeq || seq < 1 || int(seq) > len(events) || !deepEqualJSON(events[seq-1], ev) ||
			ev["run_id"] != runDoc["run_id"] || ev["trial_id"] != runDoc["trial_id"] || ev["experiment_id"] != runDoc["experiment_id"] {
			return sampleEventVerification{}, evidence.NewEvidenceError("context_speed_timing_binding_mismatch")
		}
		timingObj = map[string]any{"file": anyMapOrNil(logRef), "event_seq": seq, "record": ev["data"]}
	}
	return sampleEventVerification{requestRef: reqRef, timingObj: timingObj, usage: usage}, nil
}

func usageMatchesActual(usage []map[string]any, actual any) bool {
	if len(usage) != 1 || asString(usage[0]["source"]) != "endpoint.usage" {
		return false
	}
	pt, okPT := strictInt(usage[0]["prompt_tokens"])
	act, okAct := strictInt(actual)
	return okPT && okAct && pt == act
}

package config

import (
	"fmt"
	"path"
	"sort"
	"strings"

	"inferyard/internal/evidence"
)

func validateExperimentDocument(data map[string]any) error {
	if data == nil {
		return &evidence.ContractError{Field: "experiment.schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if sv, ok := asInt64(data["schema_version"]); !ok || !isStrictInt(data["schema_version"]) || sv != SchemaVersion {
		return &evidence.ContractError{Field: "experiment.schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if err := loadPlanSchemas(); err != nil {
		return err
	}
	if err := validateWithCompiled(experimentCompiled, data, "experiment"); err != nil {
		return err
	}
	return validateExperimentSemantics(data)
}

func validatePlanDocument(data map[string]any) error {
	if data == nil {
		return &evidence.ContractError{Field: "plan.schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if sv, ok := asInt64(data["schema_version"]); !ok || !isStrictInt(data["schema_version"]) || sv != SchemaVersion {
		return &evidence.ContractError{Field: "plan.schema_version", Reason: "unsupported schema version; explicit migration required"}
	}
	if err := loadPlanSchemas(); err != nil {
		return err
	}
	if err := validateWithCompiled(planCompiled, data, "plan"); err != nil {
		return err
	}
	return validatePlanSemantics(data)
}

func validateExperimentSemantics(data map[string]any) error {
	if err := ValidateExperimentProfile(data); err != nil {
		return err
	}
	if err := validateEnvironmentAdmission(data, "experiment.environment_admission"); err != nil {
		return err
	}
	ex, _ := asMap(data["execution"])
	comp, _ := asMap(data["comparison"])
	if (ex["order"] == "seeded") != (ex["seed"] != nil) {
		return &evidence.ContractError{Field: "experiment.execution.seed", Reason: "required exactly for seeded order"}
	}
	if (comp["mode"] == "config") != (comp["factor"] != nil) {
		return &evidence.ContractError{Field: "experiment.comparison.factor", Reason: "required exactly for config mode"}
	}
	workloads, _ := asSlice(data["workloads"])
	wids := make([]string, 0, len(workloads))
	for _, rw := range workloads {
		wm, _ := asMap(rw)
		wids = append(wids, stringVal(wm["workload_id"]))
	}
	if err := checkUniqueStrings(wids, "experiment.workloads"); err != nil {
		return err
	}
	for i, rw := range workloads {
		w, _ := asMap(rw)
		wPath := fmt.Sprintf("experiment.workloads[%d]", i)
		for _, f := range []string{"config", "bundle"} {
			ref, _ := asMap(w[f])
			if err := evidence.ValidateArtifactReference(ref, wPath+"."+f+".path"); err != nil {
				return err
			}
		}
		tol := int64(0)
		if tRaw, exists := w["input_tolerance_tokens"]; exists {
			tol, _ = asInt64(tRaw)
		}
		targetRaw := w["input_target_tokens"]
		if targetRaw == nil && tol != 0 {
			return &evidence.ContractError{Field: wPath + ".input_tolerance_tokens", Reason: "requires target and a positive lower bound"}
		}
		if targetRaw != nil {
			target, _ := asInt64(targetRaw)
			if tol >= target {
				return &evidence.ContractError{Field: wPath + ".input_tolerance_tokens", Reason: "requires target and a positive lower bound"}
			}
		}
		proto, _ := asMap(w["protocol"])
		if _, hasOM := w["output_mode"]; hasOM && (w["purpose"] != "performance" || proto["kind"] != "fixed") {
			return &evidence.ContractError{Field: wPath + ".output_mode", Reason: "requires fixed performance workload"}
		}
		caseIDs, _ := stringSlice(proto["case_ids"])
		if err := checkUniqueStrings(caseIDs, wPath+".protocol.case_ids"); err != nil {
			return err
		}
		if proto["kind"] == "duration" {
			dur, _ := asFloat64(proto["duration_seconds"])
			win, _ := asFloat64(proto["window_seconds"])
			drain, _ := asFloat64(proto["drain_timeout_seconds"])
			timeout, _ := asFloat64(w["timeout_seconds"])
			if dur < 1e-9 || win < 1e-9 || drain < 1e-9 {
				return &evidence.ContractError{Field: wPath + ".protocol", Reason: "duration below clock resolution"}
			}
			if dur/win > 100_000 {
				return &evidence.ContractError{Field: wPath + ".protocol", Reason: "window expansion limit exceeded"}
			}
			if w["purpose"] != "stability" {
				return &evidence.ContractError{Field: wPath + ".purpose", Reason: "duration requires stability purpose"}
			}
			if win > dur {
				return &evidence.ContractError{Field: wPath + ".protocol.window_seconds", Reason: "exceeds duration"}
			}
			if drain < timeout {
				return &evidence.ContractError{Field: wPath + ".protocol.drain_timeout_seconds", Reason: "below deadline"}
			}
		} else if w["purpose"] == "stability" {
			return &evidence.ContractError{Field: wPath + ".protocol.kind", Reason: "stability requires duration protocol"}
		}
	}
	return nil
}

func validatePlanSemantics(data map[string]any) error {
	exp, _ := asMap(data["experiment"])
	if err := validateExperimentSemantics(exp); err != nil {
		return err
	}
	trials, _ := asSlice(data["trials"])
	if exp["profile"] == ContextSpeedProfile {
		if len(trials) != 5 {
			return &evidence.ContractError{Field: "plan.trials", Reason: "context speed requires frozen repeat order"}
		}
		for i, rt := range trials {
			tm, _ := asMap(rt)
			if ri, ok := asInt64(tm["repeat_index"]); !ok || ri != int64(i) {
				return &evidence.ContractError{Field: "plan.trials", Reason: "context speed requires frozen repeat order"}
			}
		}
	}
	trialIDs := make([]string, 0, len(trials))
	for _, rt := range trials {
		tm, _ := asMap(rt)
		trialIDs = append(trialIDs, stringVal(tm["trial_id"]))
	}
	if err := checkUniqueStrings(trialIDs, "plan.trials"); err != nil {
		return err
	}
	workloads := map[string]map[string]any{}
	rawWorkloads, _ := asSlice(exp["workloads"])
	for _, rw := range rawWorkloads {
		wm, _ := asMap(rw)
		workloads[stringVal(wm["workload_id"])] = wm
	}
	bindings, _ := asSlice(data["runtime_bindings"])
	bIDs := make([]string, 0, len(bindings))
	bSet := map[string]bool{}
	for _, rb := range bindings {
		bm, _ := asMap(rb)
		wid := stringVal(bm["workload_id"])
		bIDs = append(bIDs, wid)
		bSet[wid] = true
	}
	if err := checkUniqueStrings(bIDs, "plan.runtime_bindings"); err != nil {
		return err
	}
	if len(bindings) > 0 {
		if len(bSet) != len(workloads) {
			return &evidence.ContractError{Field: "plan.runtime_bindings", Reason: "bindings must cover every workload"}
		}
		for wid := range workloads {
			if !bSet[wid] {
				return &evidence.ContractError{Field: "plan.runtime_bindings", Reason: "bindings must cover every workload"}
			}
		}
	}
	for _, rb := range bindings {
		bm, _ := asMap(rb)
		cfgRef, _ := asMap(bm["config"])
		if err := evidence.ValidateArtifactReference(cfgRef, "plan.runtime_bindings.config"); err != nil {
			return err
		}
		origin := stringVal(bm["source_directory"])
		if !strings.HasPrefix(origin, "/") && !isWindowsAbsPath(origin) && !path.IsAbs(origin) {
			return &evidence.ContractError{Field: "plan.runtime_bindings.source_directory", Reason: "requires absolute origin"}
		}
	}
	return validatePlanTrialsAndTotals(data, exp, workloads, trials)
}

func validatePlanTrialsAndTotals(
	data, exp map[string]any, workloads map[string]map[string]any, trials []any,
) error {
	ex, _ := asMap(exp["execution"])
	repeats := map[string][]int64{}
	for wid := range workloads {
		repeats[wid] = nil
	}
	var totalLimit int64
	var totalReqSec, totalAllSec float64
	for i, rt := range trials {
		t, _ := asMap(rt)
		tPath := fmt.Sprintf("plan.trials[%d]", i)
		wid := stringVal(t["workload_id"])
		w, exists := workloads[wid]
		if !exists {
			return &evidence.ContractError{Field: tPath + ".workload_id", Reason: "unknown workload"}
		}
		ri, _ := asInt64(t["repeat_index"])
		repeats[wid] = append(repeats[wid], ri)
		caseOrder, _ := stringSlice(t["case_order"])
		if err := checkUniqueStrings(caseOrder, tPath+".case_order"); err != nil {
			return err
		}
		proto, _ := asMap(w["protocol"])
		protoCases, _ := stringSlice(proto["case_ids"])
		if !sameStringSet(caseOrder, protoCases) {
			return &evidence.ContractError{Field: tPath + ".case_order", Reason: "does not match frozen case set"}
		}
		if ex["order"] == "fixed" && !sameStringSlice(caseOrder, protoCases) {
			return &evidence.ContractError{Field: tPath + ".case_order", Reason: "fixed order changed"}
		}
		limit, reqNum, totNum, err := workloadBudgetNums(w)
		if err != nil {
			return err
		}
		tLimit, _ := asInt64(t["request_limit"])
		tReq, _ := asFloat64(t["request_budget_seconds"])
		tTot, _ := asFloat64(t["total_budget_seconds"])
		if tLimit != limit {
			return &evidence.ContractError{Field: tPath + ".request_limit", Reason: "inconsistent request limit"}
		}
		if !mathIsClose(tReq, reqNum.f) {
			return &evidence.ContractError{Field: tPath + ".request_budget_seconds", Reason: "inconsistent budget"}
		}
		if !mathIsClose(tTot, totNum.f) {
			return &evidence.ContractError{Field: tPath + ".total_budget_seconds", Reason: "inconsistent total budget"}
		}
		totalLimit += tLimit
		totalReqSec += tReq
		totalAllSec += tTot
	}
	for wid, indices := range repeats {
		wantRepeats, _ := asInt64(workloads[wid]["repeats"])
		if int64(len(indices)) != wantRepeats {
			return &evidence.ContractError{Field: "plan.trials", Reason: "missing or duplicate repetition"}
		}
		sorted := append([]int64(nil), indices...)
		sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
		for idx, val := range sorted {
			if val != int64(idx) {
				return &evidence.ContractError{Field: "plan.trials", Reason: "missing or duplicate repetition"}
			}
		}
	}
	pLimit, _ := asInt64(data["request_limit"])
	pReq, _ := asFloat64(data["request_budget_seconds"])
	pTot, _ := asFloat64(data["total_budget_seconds"])
	budget, _ := asMap(exp["budget"])
	maxReqs, _ := asInt64(budget["max_requests"])
	maxWall, _ := asFloat64(budget["max_wall_seconds"])
	if pLimit != totalLimit || !mathIsClose(pReq, totalReqSec) {
		return &evidence.ContractError{Field: "plan", Reason: "totals do not match trials"}
	}
	if !mathIsClose(pTot, totalAllSec) {
		return &evidence.ContractError{Field: "plan.total_budget_seconds", Reason: "totals do not match trials"}
	}
	if totalLimit > maxReqs || pTot > maxWall {
		return &evidence.ContractError{Field: "plan", Reason: "exceeds frozen budget"}
	}
	wantHash, err := PlanHash(data)
	if err != nil || data["plan_sha256"] != wantHash {
		return &evidence.ContractError{Field: "plan.plan_sha256", Reason: "content hash mismatch"}
	}
	return nil
}

func sameStringSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	set := make(map[string]bool, len(a))
	for _, s := range a {
		set[s] = true
	}
	for _, s := range b {
		if !set[s] {
			return false
		}
	}
	return true
}

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

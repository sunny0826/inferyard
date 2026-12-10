package reporting

import (
	"context"
	"os"
	"path/filepath"
	"sort"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

// LoadTotalApplicability verifies total-control-binding.json and evaluates total-observer-applicability.v2
// against a target run, matching reporting/total_applicability.py:load_total_applicability.
func LoadTotalApplicability(
	ctx context.Context,
	overheadRoot, targetRoot string,
	data *analysis.TrialData,
	sourceRoots [][2]string,
	legacySourceBinding bool,
) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolvedOverhead, err := evidence.ResolvePath(overheadRoot)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	resolvedTarget, err := evidence.ResolvePath(targetRoot)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	bindingPath, err := evidence.LocalFile(resolvedOverhead, "total-control-binding.json")
	if err != nil {
		return nil, err
	}
	info, statErr := os.Lstat(bindingPath)
	if statErr != nil || !info.Mode().IsRegular() {
		return map[string]any{
			"eligible": false,
			"reasons":  []string{"formal_trial_total_observer_evidence_missing"},
		}, nil
	}
	ref, err := evidence.ReadJSONObject(bindingPath)
	if err != nil {
		return nil, err
	}
	refPath, okPath := ref["path"].(string)
	_, hasSHA := ref["manifest_sha256"]
	if len(ref) != 3 || ref["definition"] != "total_observer_binding.v1" || !hasSHA || !okPath || !filepath.IsAbs(refPath) {
		return nil, evidence.NewEvidenceError("total_control_binding_reference_invalid")
	}
	var extRoot string
	if len(sourceRoots) > 0 {
		extRoot, err = evidence.ResolveSourceFrom(resolvedOverhead, refPath, sourceRoots)
	} else {
		extRoot, err = evidence.ResolvePath(refPath)
	}
	if err != nil {
		return nil, err
	}
	extManifestPath, err := evidence.LocalFile(extRoot, "manifest.json")
	if err != nil {
		return nil, err
	}
	extManifestSHA, _, shaErr := evidence.SHA256File(extManifestPath)
	if shaErr != nil || extManifestSHA != ref["manifest_sha256"] {
		return nil, evidence.NewEvidenceError("total_control_binding_manifest_mismatch")
	}
	verifiedTrials := map[string]*VerifiedTrialRecord{}
	assessment, err := VerifyExtensionPacket(ctx, extRoot, verifiedTrials)
	if err != nil {
		return nil, err
	}
	packetPath, err := evidence.LocalFile(extRoot, "packet.json")
	if err != nil {
		return nil, err
	}
	packet, err := evidence.ReadJSONObject(packetPath)
	if err != nil {
		return nil, err
	}
	spec := asMap(packet["spec"])
	arms := asMapSlice(packet["rows"])
	guard := nonNilMap(asMap(packet["guard"]))

	expectedCases := make([]string, len(data.Requests))
	expectedOutputs := make([]any, len(data.Requests))
	targetIncomplete := false
	for i, r := range data.Requests {
		proj := OverheadRequestProjection(r, false, false, false)
		expectedCases[i] = asString(proj["case_id"])
		expectedOutputs[i] = proj["output_identity"]
		if proj["execution_state"] != "completed" || proj["output_identity"] == nil {
			targetIncomplete = true
		}
	}
	clock, err := ClockSpan(resolvedTarget)
	if err != nil {
		return nil, err
	}
	reasons := map[string]struct{}{}
	if spec["definition"] != "total_observer_control.v2" {
		reasons["formal_trial_total_observer_protocol_required"] = struct{}{}
	}
	if packet["evidence_kind"] != "live" || assessment["hardware_qualified"] != true {
		reasons["full_lifecycle_observer_not_qualified"] = struct{}{}
	}
	if !evidence.ValuesEqual(expectedCases, spec["case_ids"]) {
		reasons["total_control_target_case_order_mismatch"] = struct{}{}
	}
	if targetIncomplete {
		reasons["total_control_target_execution_incomplete"] = struct{}{}
	}
	outputDiff := len(arms) != 4
	if !outputDiff {
		for _, a := range arms {
			aReqs := asMapSlice(a["requests"])
			aOuts := make([]any, len(aReqs))
			for i, r := range aReqs {
				aOuts[i] = r["output_sha256"]
			}
			if !evidence.ValuesEqual(aOuts, expectedOutputs) {
				outputDiff = true
				break
			}
		}
	}
	if outputDiff {
		reasons["total_control_target_output_work_differs"] = struct{}{}
	}
	bootID, okBoot := clock["boot_id"].(string)
	if !okBoot || bootID == "" || guard["clock_id"] != bootID+":CLOCK_MONOTONIC" {
		reasons["total_control_cross_boot_or_unknown_not_qualified"] = struct{}{}
	}
	startNS, okStart := strictInt(clock["start_ns"])
	notBefore := !okStart
	if !notBefore {
		for _, a := range arms {
			afterNS, okAfter := strictInt(a["after_close_ns"])
			if !okAfter || afterNS >= startNS {
				notBefore = true
				break
			}
		}
	}
	if notBefore {
		reasons["total_control_not_before_target"] = struct{}{}
	}
	if len(verifiedTrials) != 2 {
		reasons["total_control_verified_on_arms_required"] = struct{}{}
	}

	targetEv, err := evidence.LoadTrialEvidence(resolvedTarget, evidence.LoadOptions{AllowUnsealed: true})
	if err != nil {
		return nil, err
	}
	targetCollector, err := targetEv.Observation("collector", "", "")
	if err != nil {
		return nil, err
	}
	if targetCollector == nil {
		return nil, evidence.NewEvidenceError("total_control_target_collector_missing")
	}

	relKeys := make([]string, 0, len(verifiedTrials))
	for rel := range verifiedTrials {
		relKeys = append(relKeys, rel)
	}
	sort.Strings(relKeys)
	for _, rel := range relKeys {
		rec := verifiedTrials[rel]
		dr, err := domainReasons(rec.Data, data, legacySourceBinding)
		if err != nil {
			return nil, err
		}
		for _, r := range dr {
			reasons[r] = struct{}{}
		}
		armPath, err := evidence.LocalFile(extRoot, rel)
		if err != nil {
			return nil, err
		}
		armEv, err := evidence.LoadTrialEvidence(armPath, evidence.LoadOptions{AllowUnsealed: true})
		if err != nil {
			return nil, err
		}
		coll, err := armEv.Observation("collector", "", "")
		if err != nil {
			return nil, err
		}
		if coll == nil {
			return nil, evidence.NewEvidenceError("total_control_arm_collector_missing")
		}
		for _, k := range []string{"collector", "sensors", "interval_ms"} {
			if !evidence.ValuesEqual(coll[k], targetCollector[k]) {
				reasons["total_control_target_collector_mismatch"] = struct{}{}
				break
			}
		}
	}

	bindingSHA, _, err := evidence.SHA256File(bindingPath)
	if err != nil {
		return nil, err
	}
	src := deepCopyMap(ref)
	src["binding_sha256"] = bindingSHA
	sortedReasons := sortedSetKeys(reasons)
	return map[string]any{
		"definition":      "total-observer-applicability.v2",
		"eligible":        len(sortedReasons) == 0,
		"reasons":         sortedReasons,
		"tolerance_ratio": spec["tolerance_ratio"],
		"assessment":      assessment,
		"source":          src,
		"limitations": []string{
			"same_boot_preceding_calibration_only",
			"exact_observed_output_work_only",
			"baseline_response_preservation_is_not_zero_cost",
			"common_independent_guard_and_dirty_lock_cost_not_estimated",
		},
	}, nil
}

// LoadPerformanceEvidenceV3 combines total-observer applicability and optional incremental ABBA
// diagnostic evidence for comparison v3, matching reporting/total_applicability.py:load_performance_evidence_v3.
func LoadPerformanceEvidenceV3(
	ctx context.Context,
	overheadRoot, targetRoot string,
	data *analysis.TrialData,
	reference map[string]any,
	sourceRoots [][2]string,
	legacySourceBinding bool,
) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolvedOverhead, err := evidence.ResolvePath(overheadRoot)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	resolvedTarget, err := evidence.ResolvePath(targetRoot)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	total, err := LoadTotalApplicability(ctx, resolvedOverhead, resolvedTarget, data, sourceRoots, legacySourceBinding)
	if err != nil {
		return nil, err
	}
	incremental := map[string]any{"status": "not_supplied"}
	assessment := map[string]any{}
	qualified := map[string]any{}

	protoPath, err := evidence.LocalFile(resolvedOverhead, "protocol.json")
	if err != nil {
		return nil, err
	}
	if _, statErr := os.Lstat(protoPath); statErr == nil {
		assessment, err = ReadOverhead(ctx, resolvedOverhead, ReadOverheadOptions{
			TargetPath:          resolvedTarget,
			TargetData:          data,
			LegacySourceBinding: legacySourceBinding,
		})
		if err != nil {
			return nil, err
		}
		trialsPath, err := evidence.LocalFile(resolvedOverhead, "trials.json")
		if err != nil {
			return nil, err
		}
		protoSHA, _, err := evidence.SHA256File(protoPath)
		if err != nil {
			return nil, err
		}
		trialsSHA, _, err := evidence.SHA256File(trialsPath)
		if err != nil {
			return nil, err
		}
		incStatus := "limited"
		if asBool(assessment["passed"]) {
			incStatus = "passed"
		}
		incremental = map[string]any{
			"status":          incStatus,
			"assessment":      assessment,
			"protocol_sha256": protoSHA,
			"trials_sha256":   trialsSHA,
		}
	}
	if len(assessment) > 0 &&
		asBool(assessment["passed"]) &&
		asBool(asMap(assessment["target_binding"])["applicable"]) &&
		asBool(asMap(assessment["environment_binding"])["eligible"]) {
		clock, err := ClockSpan(resolvedTarget)
		if err != nil {
			return nil, err
		}
		trialsPath, err := evidence.LocalFile(resolvedOverhead, "trials.json")
		if err != nil {
			return nil, err
		}
		rawTrials, err := evidence.ReadJSON(trialsPath)
		if err != nil {
			return nil, err
		}
		trialEntries, okTE := strictMapSlice(rawTrials)
		if !okTE {
			return nil, evidence.NewEvidenceError("invalid_json_evidence")
		}
		armSpans := make([]map[string]any, len(trialEntries))
		for i, e := range trialEntries {
			armPath, err := evidence.LocalFile(resolvedOverhead, asString(e["path"]))
			if err != nil {
				return nil, err
			}
			armSpans[i], err = ClockSpan(armPath)
			if err != nil {
				return nil, err
			}
		}
		bootID := asString(clock["boot_id"])
		startNS, okStart := strictInt(clock["start_ns"])
		if bootID != "" && okStart && len(armSpans) == 4 {
			allBefore := true
			for _, a := range armSpans {
				endNS, okEnd := strictInt(a["end_ns"])
				if asString(a["boot_id"]) != bootID || !okEnd || endNS >= startNS {
					allBefore = false
					break
				}
			}
			if allBefore {
				qualified = assessment
			}
		}
	}

	manifestPath, err := evidence.LocalFile(resolvedTarget, "manifest.json")
	if err != nil {
		return nil, err
	}
	expected := reference["manifest_sha256"]
	mInfo, mStatErr := os.Lstat(manifestPath)
	if expected == nil {
		if mStatErr == nil {
			return nil, evidence.NewEvidenceError("performance_target_changed_during_read")
		}
	} else {
		if mStatErr != nil || !mInfo.Mode().IsRegular() {
			return nil, evidence.NewEvidenceError("performance_target_changed_during_read")
		}
		gotSHA, _, shaErr := evidence.SHA256File(manifestPath)
		if shaErr != nil || gotSHA != expected {
			return nil, evidence.NewEvidenceError("performance_target_changed_during_read")
		}
	}
	return map[string]any{
		"eligible":               total["eligible"],
		"reasons":                total["reasons"],
		"target_run_id":          data.Run["run_id"],
		"target_manifest_sha256": expected,
		"tolerance_ratio":        total["tolerance_ratio"],
		"source":                 map[string]any{"path": resolvedOverhead},
		"assessment":             qualified,
		"incremental_diagnostic": incremental,
		"total_observer_binding": total,
	}, nil
}

package reporting

import (
	"sort"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

func attachOverheadTargetBinding(
	result, protocol map[string]any,
	trials, environments []map[string]any,
	armIdentity map[string]any,
	armToolVersion string,
	isV3 bool,
	opts ReadOverheadOptions,
) error {
	targetResolved, err := evidence.ResolvePath(opts.TargetPath)
	if err != nil {
		return evidence.NewEvidenceError("unsafe_evidence_path")
	}
	targetData := opts.TargetData
	var targetEv *evidence.TrialEvidence
	if targetData == nil {
		targetData, err = analysis.ReadTrial(targetResolved, analysis.ReadTrialOptions{AllowUnsealed: true})
		if err != nil {
			return err
		}
		targetEv = targetData.Evidence
	} else if targetData.Evidence != nil && targetData.Evidence.Root() == targetResolved && !targetData.Evidence.Projection() {
		targetEv = targetData.Evidence
	} else {
		targetEv, err = evidence.LoadTrialEvidence(targetResolved, evidence.LoadOptions{AllowUnsealed: true})
		if err != nil {
			return err
		}
	}
	targetColl, err := sealedObservation(targetEv, "collector", "prepare")
	if err != nil {
		return err
	}
	var armReqs []map[string]any
	if len(trials) > 0 {
		armReqs = asMapSlice(trials[0]["requests"])
	}
	tb, err := bindTarget(
		targetResolved, targetData, protocol, armIdentity, armReqs, result, targetColl,
		targetEv, armToolVersion, opts.LegacySourceBinding,
	)
	if err != nil {
		return err
	}
	result["target_binding"] = tb
	targetEnvRec, err := EnvironmentRecord(targetResolved, targetData, isV3, targetEv)
	if err != nil {
		return err
	}
	result["environment_binding"] = AssessEnvironments(environments, targetEnvRec)
	return nil
}

func bindTarget(
	root string,
	data *analysis.TrialData,
	protocol map[string]any,
	armIdentity map[string]any,
	armRequests []map[string]any,
	result map[string]any,
	collector map[string]any,
	reads *evidence.TrialEvidence,
	armToolVersion string,
	legacySourceBinding bool,
) (map[string]any, error) {
	resolved, err := evidence.ResolvePath(root)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_evidence_reference")
	}
	ev := reads
	if ev == nil {
		ev, err = evidence.LoadTrialEvidence(resolved, evidence.LoadOptions{AllowUnsealed: true})
		if err != nil {
			return nil, err
		}
	}
	if ev.Root() != resolved || ev.Projection() {
		return nil, evidence.NewEvidenceError("invalid_evidence_reference")
	}
	reasons := []string{}
	if !asBool(result["passed"]) {
		reasons = append(reasons, "overhead_preflight_not_passed")
	}
	for _, kind := range []string{"config", "bundle"} {
		inRef, err := ev.InputDocumentRef(kind)
		if err != nil {
			return nil, err
		}
		if err := evidence.VerifyReference(resolved, inRef, ev); err != nil {
			return nil, err
		}
		dig, err := ev.InputDigest(kind)
		if err != nil {
			return nil, err
		}
		if dig != protocol[kind+"_sha256"] {
			reasons = append(reasons, "target_"+kind+"_mismatch")
		}
	}
	if legacySourceBinding {
		if data.Run["tool_source_sha256"] != protocol["tool_source_sha256"] {
			reasons = append(reasons, "target_tool_mismatch")
		}
	} else {
		tv := asString(data.Run["tool_version"])
		if tv == "" || (armToolVersion != "" && tv != armToolVersion) {
			reasons = append(reasons, "target_tool_mismatch")
		}
	}
	if !evidence.ValuesEqual(WorkloadIdentity(data), armIdentity) {
		reasons = append(reasons, "target_workload_mismatch")
	}
	targetCaseIDs := make([]string, len(data.Requests))
	targetOutputs := make([]any, len(data.Requests))
	allCompleted := true
	for i, r := range data.Requests {
		proj := OverheadRequestProjection(r, false, false, false)
		targetCaseIDs[i] = asString(proj["case_id"])
		targetOutputs[i] = proj["output_identity"]
		if proj["execution_state"] != "completed" {
			allCompleted = false
		}
	}
	if !evidence.ValuesEqual(targetCaseIDs, protocol["case_ids"]) {
		reasons = append(reasons, "target_case_order_mismatch")
	}
	if data.Summary["stop_reason"] != "plan_finished" || !allCompleted {
		reasons = append(reasons, "target_execution_incomplete")
	}
	armOutputs := make([]any, len(armRequests))
	for i, r := range armRequests {
		armOutputs[i] = r["output_identity"]
	}
	if !evidence.ValuesEqual(targetOutputs, armOutputs) {
		reasons = append(reasons, "target_output_work_differs")
	}
	expectedCollector := "linux-resource.v2"
	if rc, exists := protocol["resource_collector"]; exists {
		expectedCollector = asString(rc)
	}
	if asString(collector["collector"]) != expectedCollector {
		reasons = append(reasons, "target_collector_mismatch")
	}
	for _, spec := range [][3]string{
		{"collector_overhead_abba.v2", "observer", "target_common_observer_mismatch"},
		{"collector_overhead_abba.v3", "boundary_observer", "target_boundary_observer_mismatch"},
	} {
		if protocol["kind"] == spec[0] {
			hasObs, err := ev.HasObservation(spec[1], "prepare", "")
			if err != nil {
				return nil, err
			}
			if !hasObs {
				reasons = append(reasons, spec[2])
			} else {
				obs, err := sealedObservation(ev, spec[1], "prepare")
				if err != nil {
					return nil, err
				}
				if !evidence.ValuesEqual(obs, protocol[spec[1]]) {
					reasons = append(reasons, spec[2])
				}
			}
		}
	}
	manifestPath, err := evidence.LocalFile(resolved, "manifest.json")
	if err != nil {
		return nil, err
	}
	manifestSHA, _, err := evidence.SHA256File(manifestPath)
	if err != nil {
		return nil, err
	}
	sort.Strings(reasons)
	return map[string]any{
		"definition":                      "exact_observed_workload_overhead_binding.v1",
		"applicable":                      len(reasons) == 0,
		"reasons":                         reasons,
		"target_run_id":                   data.Run["run_id"],
		"target_manifest_sha256":          manifestSHA,
		"protocol_sha256":                 protocol["protocol_sha256"],
		"performance_comparison_eligible": false,
		"limitations": []string{
			"exact_config_includes_service_process_identity",
			"no_extrapolation_to_different_workloads_or_duration_protocols",
			"environment_and_pair_comparability_require_separate_qualification",
		},
	}, nil
}

package reporting

import (
	"context"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

// ReadOverheadOptions configures ReadOverhead target binding and source-binding compatibility.
type ReadOverheadOptions struct {
	TargetPath          string
	TargetData          *analysis.TrialData
	LegacySourceBinding bool
}

// WorkloadIdentity extracts the canonical workload and experiment identity from a reduced trial,
// matching cli/src/inferyard/runtime/overhead_binding.py:workload_identity.
func WorkloadIdentity(data *analysis.TrialData) map[string]any {
	if data == nil || data.Plan == nil || data.Run == nil {
		return nil
	}
	exp := asMap(data.Plan["experiment"])
	trialID := asString(data.Run["trial_id"])
	var workloadID string
	foundTrial := false
	for _, t := range asMapSlice(data.Plan["trials"]) {
		if asString(t["trial_id"]) == trialID {
			workloadID = asString(t["workload_id"])
			foundTrial = true
			break
		}
	}
	if !foundTrial {
		return nil
	}
	var workload map[string]any
	for _, w := range asMapSlice(exp["workloads"]) {
		if asString(w["workload_id"]) == workloadID {
			workload = w
			break
		}
	}
	if workload == nil {
		return nil
	}
	out := map[string]any{
		"workload":                workload,
		"definition_versions":     exp["definition_versions"],
		"performance_environment": exp["performance_environment"],
		"capacity_stop":           exp["capacity_stop"],
		"safety":                  exp["safety"],
	}
	if rc, exists := exp["resource_comparison"]; exists {
		out["resource_comparison"] = rc
	}
	return out
}

func sealedObservation(ev *evidence.TrialEvidence, kind, stage string) (map[string]any, error) {
	if stage == "" {
		stage = "prepare"
	}
	val, err := ev.Observation(kind, stage, "")
	if err != nil {
		return nil, err
	}
	if val == nil {
		return nil, evidence.NewEvidenceError("overhead_" + kind + "_unsealed")
	}
	ref, err := ev.ObservationRef(kind, stage, "")
	if err != nil {
		return nil, err
	}
	manifest := ev.Manifest()
	files := asMap(asMap(manifest)["files"])
	if ref == nil || manifest == nil || files[asString(ref["path"])] == nil {
		return nil, evidence.NewEvidenceError("overhead_" + kind + "_unsealed")
	}
	if err := evidence.VerifyReference(ev.Root(), ref, ev); err != nil {
		return nil, err
	}
	return val, nil
}

func projectOverheadRequests(rows []map[string]any, protocol map[string]any) []map[string]any {
	_, firstEvents := protocol["first_event_contract"]
	_, engineRates := protocol["engine_rate_contract"]
	_, blockGaps := protocol["block_gap_contract"]
	out := make([]map[string]any, len(rows))
	for i, r := range rows {
		out[i] = OverheadRequestProjection(r, firstEvents, engineRates, blockGaps)
	}
	return out
}

// ReadOverhead recomputes an ABBA collector overhead assessment from sealed trials on disk,
// matching cli/src/inferyard/runtime/overhead_runner.py:read_overhead.
func ReadOverhead(ctx context.Context, root string, opts ReadOverheadOptions) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := evidence.ResolvePath(root)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	protoPath, err := evidence.LocalFile(resolved, "protocol.json")
	if err != nil {
		return nil, err
	}
	protocol, err := evidence.ReadJSONObject(protoPath)
	if err != nil {
		return nil, err
	}
	if err := ValidateOverheadProtocol(protocol); err != nil {
		return nil, err
	}
	trialsPath, err := evidence.LocalFile(resolved, "trials.json")
	if err != nil {
		return nil, err
	}
	rawIndex, err := evidence.ReadJSON(trialsPath)
	if err != nil {
		return nil, err
	}
	index, okIdx := strictMapSlice(rawIndex)
	if !okIdx {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}

	offCollector := "resource_off"
	switch protocol["kind"] {
	case "collector_overhead_abba.v2":
		offCollector = "environment-only.v1"
	case "collector_overhead_abba.v3":
		offCollector = "boundary-only.v1"
	}
	isV3 := protocol["kind"] == "collector_overhead_abba.v3"
	expectedCollector := "linux-resource.v2"
	if rc, exists := protocol["resource_collector"]; exists {
		expectedCollector = asString(rc)
	}
	protoInterval, _ := strictInt(protocol["interval_ms"])

	trials := make([]map[string]any, 0, len(index))
	seenRuns := map[string]bool{}
	environments := []map[string]any{}
	var armIdentity map[string]any
	armToolVersion := ""

	for _, entry := range index {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		relPath, okPath := entry["path"].(string)
		if !okPath {
			return nil, evidence.NewEvidenceError("unsafe_evidence_path")
		}
		armPath, err := evidence.LocalFile(resolved, relPath)
		if err != nil {
			return nil, err
		}
		data, err := analysis.ReadTrial(armPath, analysis.ReadTrialOptions{AllowUnsealed: true})
		if err != nil {
			return nil, err
		}
		ev := data.Evidence
		if opts.TargetPath != "" {
			envRec, err := EnvironmentRecord(armPath, data, isV3, ev)
			if err != nil {
				return nil, err
			}
			environments = append(environments, envRec)
		}
		identity := WorkloadIdentity(data)
		if armIdentity != nil && !evidence.ValuesEqual(identity, armIdentity) {
			return nil, evidence.NewEvidenceError("overhead_arm_workload_mismatch")
		}
		armIdentity = identity
		toolVer := asString(data.Run["tool_version"])
		if toolVer == "" || (armToolVersion != "" && toolVer != armToolVersion) {
			return nil, evidence.NewEvidenceError("overhead_tool_mismatch")
		}
		armToolVersion = toolVer
		cfgInterval, okCI := strictInt(asMap(data.Config["telemetry"])["interval_ms"])
		if !okCI || cfgInterval != protoInterval {
			return nil, evidence.NewEvidenceError("overhead_interval_mismatch")
		}
		runID := asString(data.Run["run_id"])
		if seenRuns[runID] || !evidence.ValuesEqual(runID, entry["run_id"]) {
			return nil, evidence.NewEvidenceError("overhead_duplicate_or_mismatched_run")
		}
		seenRuns[runID] = true
		manifestPath, err := evidence.LocalFile(armPath, "manifest.json")
		if err != nil {
			return nil, err
		}
		mSHA, _, shaErr := evidence.SHA256File(manifestPath)
		if shaErr != nil || mSHA != entry["manifest_sha256"] {
			return nil, evidence.NewEvidenceError("overhead_manifest_mismatch")
		}
		if data.Run["tool_source_sha256"] != protocol["tool_source_sha256"] {
			return nil, evidence.NewEvidenceError("overhead_tool_mismatch")
		}
		for _, name := range []string{"config", "bundle"} {
			inRef, err := ev.InputDocumentRef(name)
			if err != nil {
				return nil, err
			}
			if err := evidence.VerifyReference(armPath, inRef, ev); err != nil {
				return nil, err
			}
			dig, err := ev.InputDigest(name)
			if err != nil {
				return nil, err
			}
			if dig != protocol[name+"_sha256"] {
				return nil, evidence.NewEvidenceError("overhead_frozen_input_mismatch")
			}
		}
		collector, err := sealedObservation(ev, "collector", "prepare")
		if err != nil {
			return nil, err
		}
		if isV3 {
			bo, err := sealedObservation(ev, "boundary_observer", "prepare")
			if err != nil {
				return nil, err
			}
			if !evidence.ValuesEqual(bo, protocol["boundary_observer"]) {
				return nil, evidence.NewEvidenceError("overhead_boundary_observer_mismatch")
			}
		}
		if protocol["kind"] == "collector_overhead_abba.v2" {
			obs, err := sealedObservation(ev, "observer", "prepare")
			if err != nil {
				return nil, err
			}
			if !evidence.ValuesEqual(obs, protocol["observer"]) {
				return nil, evidence.NewEvidenceError("overhead_observer_mismatch")
			}
		}
		collID := asString(collector["collector"])
		mode := "on"
		if collID == offCollector {
			mode = "off"
		}
		if (collID != offCollector && collID != expectedCollector) || mode != asString(entry["mode"]) {
			return nil, evidence.NewEvidenceError("overhead_collector_mismatch")
		}
		if mode == "off" && len(data.Samples) > 0 {
			return nil, evidence.NewEvidenceError("overhead_off_arm_has_samples")
		}
		if mode == "on" && len(data.Samples) == 0 {
			return nil, evidence.NewEvidenceError("overhead_on_arm_missing_samples")
		}
		trialEntry := deepCopyMap(entry)
		trialEntry["completed"] = data.Summary["stop_reason"] == "plan_finished"
		trialEntry["requests"] = projectOverheadRequests(data.Requests, protocol)
		trials = append(trials, trialEntry)
	}

	result, err := AssessOverhead(protocol, trials)
	if err != nil {
		return nil, err
	}
	result["performance_comparison_eligible"] = false
	if opts.TargetPath != "" {
		if err := attachOverheadTargetBinding(
			result, protocol, trials, environments, armIdentity, armToolVersion, isV3, opts,
		); err != nil {
			return nil, err
		}
	}
	return result, nil
}

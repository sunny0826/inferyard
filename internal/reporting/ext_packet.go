package reporting

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

// VerifiedTrialRecord holds an independently verified on-arm trial captured during extension verification.
type VerifiedTrialRecord struct {
	Data *analysis.TrialData
}

// VerifyExtensionPacket verifies a sealed extension packet directory and replays its summary.
// When verifiedTrials is non-nil, verified total_observer_control.v2 on-arms are stored keyed by trial_path.
func VerifyExtensionPacket(
	ctx context.Context,
	root string,
	verifiedTrials map[string]*VerifiedTrialRecord,
) (map[string]any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resolved, err := evidence.ResolvePath(root)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	if err := walkLocalTree(resolved); err != nil {
		return nil, err
	}
	for _, name := range []string{"run.json", "packet.json", "summary.json"} {
		if _, err := evidence.LocalFile(resolved, name); err != nil {
			return nil, err
		}
	}
	lims, err := evidence.VerifyManifest(resolved)
	if err != nil {
		return nil, err
	}
	if len(lims) > 0 {
		return nil, evidence.NewEvidenceError("extension_packet_unsealed_or_derived_damaged")
	}
	runPath, _ := evidence.LocalFile(resolved, "run.json")
	packetPath, _ := evidence.LocalFile(resolved, "packet.json")
	runDoc, err := evidence.ReadJSONObject(runPath)
	if err != nil {
		return nil, err
	}
	packet, err := evidence.ReadJSONObject(packetPath)
	if err != nil {
		return nil, err
	}
	kind, _ := runDoc["kind"].(string)
	if (kind != "extension_packet.v1" && kind != "extension_packet.v2") ||
		!evidence.ValuesEqual(runDoc["evidence_kind"], packet["evidence_kind"]) {
		return nil, evidence.NewEvidenceError("extension_packet_origin_mismatch")
	}
	if packet["evidence_kind"] == "live" {
		if err := verifyLiveExtensionPacket(ctx, resolved, runDoc, packet, verifiedTrials); err != nil {
			return nil, err
		}
	}
	summary, err := ReduceExtensionPacket(packet)
	if err != nil {
		return nil, err
	}
	summaryPath, _ := evidence.LocalFile(resolved, "summary.json")
	savedSummary, err := evidence.ReadJSONObject(summaryPath)
	if err != nil {
		return nil, err
	}
	if !evidence.ValuesEqual(summary, savedSummary) {
		return nil, evidence.NewEvidenceError("extension_packet_does_not_replay")
	}
	if kind == "extension_packet.v1" {
		return nil, &evidence.UnsupportedFormatError{
			Artifact:        "extension packet",
			SavedVersion:    "extension_packet.v1",
			SupportedLabels: []string{"extension_packet.v2"},
			Message:         "unsupported_format",
		}
	}
	return summary, nil
}

func walkLocalTree(resolvedRoot string) error {
	info, err := os.Lstat(resolvedRoot)
	if err != nil || !info.IsDir() {
		return evidence.NewEvidenceError("verify_requires_artifact_directory")
	}
	return filepath.WalkDir(resolvedRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == resolvedRoot {
			return nil
		}
		rel, err := filepath.Rel(resolvedRoot, p)
		if err != nil {
			return evidence.NewEvidenceError("unsafe_evidence_path")
		}
		if _, err := evidence.LocalFile(resolvedRoot, filepath.ToSlash(rel)); err != nil {
			return err
		}
		return nil
	})
}

func verifyLiveExtensionPacket(
	ctx context.Context,
	root string,
	runDoc, packet map[string]any,
	verifiedTrials map[string]*VerifiedTrialRecord,
) error {
	if runDoc["origin"] != "live_driver" {
		return evidence.NewEvidenceError("extension_live_origin_unverified")
	}
	planPath, err := evidence.LocalFile(root, "plan.json")
	if err != nil {
		return err
	}
	planDoc, err := evidence.ReadJSONObject(planPath)
	if err != nil {
		return err
	}
	if !evidence.ValuesEqual(planDoc["spec"], packet["spec"]) {
		return evidence.NewEvidenceError("extension_live_plan_binding_mismatch")
	}
	idPath, err := evidence.LocalFile(root, "identity.json")
	if err != nil {
		return err
	}
	idDoc, err := evidence.ReadJSONObject(idPath)
	if err != nil {
		return err
	}
	if idDoc["verification"] != "verified" {
		return evidence.NewEvidenceError("extension_live_identity_unverified")
	}
	children, err := readChildEvidenceList(root)
	if err != nil {
		return err
	}
	for _, child := range children {
		if err := ctx.Err(); err != nil {
			return err
		}
		childRel, ok := child["path"].(string)
		if !ok {
			return evidence.NewEvidenceError("unsafe_evidence_path")
		}
		childRoot, err := evidence.LocalFile(root, childRel)
		if err != nil {
			return err
		}
		manifestPath, err := evidence.LocalFile(childRoot, "manifest.json")
		if err != nil {
			return err
		}
		gotSHA, _, shaErr := evidence.SHA256File(manifestPath)
		if shaErr != nil {
			return shaErr
		}
		if gotSHA != child["manifest_sha256"] {
			return evidence.NewEvidenceError("extension_child_observer_evidence_changed")
		}
		cLims, cErr := evidence.VerifyManifest(childRoot)
		if cErr != nil {
			return cErr
		}
		if len(cLims) > 0 {
			return evidence.NewEvidenceError("extension_child_observer_evidence_changed")
		}
	}
	if spec := asMap(packet["spec"]); spec != nil && spec["definition"] == "total_observer_control.v2" {
		return verifyControlRows(ctx, root, packet, verifiedTrials)
	}
	return nil
}

func readChildEvidenceList(root string) ([]map[string]any, error) {
	p, err := evidence.LocalFile(root, "child-evidence.json")
	if err != nil {
		return nil, err
	}
	raw, err := evidence.ReadJSON(p)
	if err != nil {
		return nil, err
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	out := make([]map[string]any, len(items))
	for i, item := range items {
		m, mOk := item.(map[string]any)
		if !mOk {
			return nil, evidence.NewEvidenceError("invalid_json_evidence")
		}
		out[i] = m
	}
	return out, nil
}

// ReduceExtensionPacket validates and replays an extension packet across all supported definitions.
func ReduceExtensionPacket(packet map[string]any) (map[string]any, error) {
	if packet == nil {
		return nil, evidence.NewEvidenceError("extension_packet_fields_invalid")
	}
	allowed := map[string]bool{"spec": true, "rows": true, "evidence_kind": true, "guard": true, "client_capacity": true}
	for k := range packet {
		if !allowed[k] {
			return nil, evidence.NewEvidenceError("extension_packet_fields_invalid")
		}
	}
	for _, req := range []string{"spec", "rows", "evidence_kind"} {
		if _, ok := packet[req]; !ok {
			return nil, evidence.NewEvidenceError("extension_packet_fields_invalid")
		}
	}
	spec := asMap(packet["spec"])
	if spec == nil {
		return nil, evidence.NewEvidenceError("extension_definition_not_supported")
	}
	kind, kindIsStr := packet["evidence_kind"].(string)
	defn := asString(spec["definition"])
	switch defn {
	case "conditional_events.v1":
		return reduceConditionalExtension(spec, packet["rows"], kind, kindIsStr)
	case "closed_concurrency.v1":
		rows, ok := strictMapSlice(packet["rows"])
		if !ok {
			return nil, evidence.NewEvidenceError("closed_case_order_or_denominator_mismatch")
		}
		var capMap map[string]any
		if rawCap, exists := packet["client_capacity"]; exists && rawCap != nil {
			capMap = asMap(rawCap)
		}
		if !kindIsStr {
			return nil, evidence.NewEvidenceError("invalid_extension_evidence_kind")
		}
		return ReduceClosedConcurrency(spec, rows, kind, capMap)
	case "native_tools.v1":
		rows, ok := strictMapSlice(packet["rows"])
		if !ok || !kindIsStr {
			return nil, evidence.NewEvidenceError("tool_denominator_or_kind_invalid")
		}
		return ReduceNativeTools(spec, rows, kind)
	case "total_observer_control.v1", "total_observer_control.v2":
		rows, ok := strictMapSlice(packet["rows"])
		if !ok {
			return nil, evidence.NewEvidenceError("total_control_four_abba_arms_required")
		}
		if !kindIsStr {
			return nil, evidence.NewEvidenceError("total_control_kind_invalid")
		}
		guard := map[string]any{}
		if rawG, exists := packet["guard"]; exists {
			g, gOk := rawG.(map[string]any)
			if !gOk {
				return nil, evidence.NewEvidenceError("total_control_guard_policy_mismatch")
			}
			guard = g
		}
		return AssessTotalObserverControl(spec, rows, guard, kind)
	default:
		return nil, evidence.NewEvidenceError("extension_definition_not_supported")
	}
}

func reduceConditionalExtension(spec map[string]any, rawRows any, kind string, kindIsStr bool) (map[string]any, error) {
	clockID, cOk := spec["clock_id"].(string)
	if len(spec) != 2 || spec["definition"] != "conditional_events.v1" || !cOk || clockID == "" {
		return nil, evidence.NewEvidenceError("conditional_event_import_spec_invalid")
	}
	if !kindIsStr || kind != "fixture" {
		return nil, evidence.NewEvidenceError("conditional_event_import_is_not_hardware_qualification")
	}
	rowsSlice, ok := anySlice(rawRows)
	if !ok || len(rowsSlice) > 128 {
		return nil, evidence.NewEvidenceError("conditional_event_import_is_not_hardware_qualification")
	}
	rows := make([]map[string]any, len(rowsSlice))
	for i, item := range rowsSlice {
		m, mOk := item.(map[string]any)
		if !mOk {
			return nil, evidence.NewEvidenceError("conditional_event_import_row_invalid")
		}
		rows[i] = m
	}
	res, err := evidence.ReduceConditionalEventImport(spec, rows, kind)
	if err != nil {
		return nil, err
	}
	if obs, ok := res["observations"].([]map[string]any); ok {
		for _, item := range obs {
			if gaps, gOk := item["intervals_ms"].([]float64); gOk {
				item["intervals_ms"] = floatsToAny(gaps)
			}
		}
	}
	return res, nil
}

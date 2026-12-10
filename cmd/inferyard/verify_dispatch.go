package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"math/big"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
)

var verifyMarkers = map[string][]string{
	"overhead":          {"result.json"},
	"repeat":            {"repetition-summary.json"},
	"rescore":           {"rescore.json", "parent-analysis.json", "parent-lineage.json"},
	"export":            {"export.json"},
	"public":            {"candidate.json", "redactions.json", "REPRODUCE.md"},
	"legacy-report":     {"index.json"},
	"comparison":        {"comparison.json"},
	"engine-comparison": {"engine-comparison.json"},
	"extension":         {"packet.json"},
}

var primaryVerifyMarker = map[string]string{
	"overhead":          "result.json",
	"repeat":            "repetition-summary.json",
	"rescore":           "rescore.json",
	"export":            "export.json",
	"public":            "candidate.json",
	"comparison":        "comparison.json",
	"engine-comparison": "engine-comparison.json",
	"extension":         "packet.json",
}

func readMarkerObject(root, name string) (map[string]any, error) {
	path, err := evidence.LocalFile(root, name)
	if err != nil {
		return nil, err
	}
	val, err := evidence.ReadJSON(path)
	if err != nil {
		return nil, err
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, evidence.NewEvidenceError("invalid_artifact_marker:" + name)
	}
	return obj, nil
}

func identifyVerifyArtifact(target string) (map[string]bool, bool, error) {
	info, err := os.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not a directory") {
			return nil, false, evidence.NewEvidenceError("verify_requires_artifact_directory")
		}
		return nil, false, evidence.NewEvidenceError("unreadable_verify_artifact")
	}
	if info.Mode().IsRegular() {
		return map[string]bool{"plan": true}, true, nil
	}
	if !info.IsDir() {
		return nil, false, evidence.NewEvidenceError("verify_requires_artifact_directory")
	}
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, false, evidence.NewEvidenceError("unreadable_verify_artifact")
	}
	names := make(map[string]bool, len(entries))
	for _, ent := range entries {
		names[ent.Name()] = true
	}
	if names["studio.json"] {
		if len(names) != 1 {
			return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
		}
		return map[string]bool{"studio-report": true}, false, nil
	}
	found := map[string]bool{}
	for kind, markers := range verifyMarkers {
		for _, m := range markers {
			if names[m] {
				found[kind] = true
				break
			}
		}
	}
	fit := names["checkpoint.json"]
	var manifest map[string]any
	if names["manifest.json"] {
		if manifest, err = readMarkerObject(target, "manifest.json"); err != nil {
			return nil, false, err
		}
		if def, _ := manifest["definition"].(string); strings.HasPrefix(def, "engine_fit_manifest.") {
			fit = true
		}
		if _, ok := manifest["evidence_layout_version"]; ok {
			found["run"] = true
		}
	}
	if names["inputs.json"] {
		found["run"] = true
	}
	if names["run.json"] {
		runDoc, err := readMarkerObject(target, "run.json")
		if err != nil {
			return nil, false, err
		}
		if kind, _ := runDoc["kind"].(string); strings.HasPrefix(kind, "extension_packet.") {
			found["extension"] = true
		} else if def, _ := runDoc["definition"].(string); strings.HasPrefix(def, "engine_fit_run.") {
			fit = true
		} else {
			found["run"] = true
		}
	}
	if fit {
		if names["index.json"] {
			return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
		}
		for k := range found {
			if k != "comparison" {
				return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts")
			}
		}
		return map[string]bool{"engine-fit": true}, false, nil
	}
	if manifest != nil {
		if policy, ok := manifest["policy"].(string); ok && strings.HasPrefix(policy, "public-summary.") {
			found["public"] = true
		}
	}
	if names["report.html"] && !found["extension"] && !found["engine-comparison"] {
		found["legacy-report"] = true
	}
	if names["batch.json"] {
		found["batch"] = true
	}
	if names["plan.json"] && !found["repeat"] && !found["extension"] && !found["run"] && !found["batch"] {
		found["plan"] = true
	}
	if names["analysis.json"] && !found["rescore"] && !found["export"] {
		return nil, false, evidence.NewEvidenceError("unsupported_verify_artifact:analysis")
	}
	if len(found) == 0 {
		return nil, false, evidence.NewEvidenceError("unsupported_verify_artifact")
	}
	if len(found) > 1 && !(len(found) == 2 && found["comparison"] && found["legacy-report"]) {
		sorted := make([]string, 0, len(found))
		for k := range found {
			sorted = append(sorted, k)
		}
		sort.Strings(sorted)
		return nil, false, evidence.NewEvidenceError("conflicting_verify_artifacts:" + strings.Join(sorted, ","))
	}
	return found, false, nil
}

func strictIntAny(v any) (any, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int32:
		return int64(n), true
	case int64:
		return n, true
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return nil, false
		}
		bi, ok := new(big.Int).SetString(s, 10)
		if !ok {
			return nil, false
		}
		if bi.IsInt64() {
			return bi.Int64(), true
		}
		return n, true
	default:
		return nil, false
	}
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func validOverheadMarker(marker map[string]any) bool {
	proto, okP := marker["protocol_sha256"].(string)
	status, okS := marker["status"].(string)
	_, okPassed := marker["passed"].(bool)
	lims, okL := marker["limitations"].([]any)
	if !okP || !isLowerHex64(proto) || !okS || (status != "evaluated" && status != "incomplete") || !okPassed || !okL {
		return false
	}
	for _, item := range lims {
		if _, ok := item.(string); !ok {
			return false
		}
	}
	return true
}

func checkVerifyMarkers(target string, kinds map[string]bool) error {
	sortedKinds := make([]string, 0, len(kinds))
	for k := range kinds {
		if k != "legacy-report" && k != "studio-report" {
			sortedKinds = append(sortedKinds, k)
		}
	}
	sort.Strings(sortedKinds)
	for _, kind := range sortedKinds {
		primary := primaryVerifyMarker[kind]
		marker, err := readMarkerObject(target, primary)
		if err != nil {
			return err
		}
		for _, verKey := range []string{"schema_version", "format_version", "report_format_version"} {
			if val, exists := marker[verKey]; exists {
				if _, ok := strictIntAny(val); !ok {
					return evidence.NewEvidenceError("invalid_artifact_version:" + primary)
				}
			}
		}
		if kind == "repeat" {
			sv, okSV := strictIntAny(marker["schema_version"])
			if !okSV || sv != int64(evidence.SchemaVersion) || marker["kind"] != "frozen_repeat_summary.phase2.v1" {
				return evidence.NewEvidenceError("unsupported_repeat_format")
			}
		}
		if kind == "overhead" && !validOverheadMarker(marker) {
			return evidence.NewEvidenceError("invalid_overhead_result_marker")
		}
	}
	if kinds["extension"] {
		if err := filepath.WalkDir(target, func(p string, _ fs.DirEntry, walkErr error) error {
			if walkErr != nil || p == target {
				return walkErr
			}
			rel, err := filepath.Rel(target, p)
			if err != nil {
				return evidence.NewEvidenceError("unsafe_evidence_path")
			}
			_, err = evidence.LocalFile(target, filepath.ToSlash(rel))
			return err
		}); err != nil {
			return err
		}
		for _, name := range []string{"run.json", "packet.json", "summary.json"} {
			if _, err := evidence.LocalFile(target, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func emitVerifiedArtifact(kind string, details map[string]any, err error, hasRoots bool) int {
	if err != nil {
		return handleVerifyError(err, hasRoots)
	}
	out := cloneTopMap(details)
	out["artifact_type"] = kind
	return emitResult(exitOK, commandResult{
		Command: "verify", Status: "verified", Completeness: "complete",
		Limitations: []string{}, Details: out,
	})
}

func dispatchVerify(
	target, sourceRun, targetRun string, loadedCfg map[string]any, rawSourceRoots []string,
) int {
	kinds, isFile, err := identifyVerifyArtifact(target)
	if err != nil {
		return handleVerifyError(err, false)
	}
	if !kinds["public"] {
		if loadedCfg != nil {
			return emitBlocked("verify", "verify.config", "only public artifacts accept configuration")
		}
		if sourceRun != "" {
			return emitBlocked("verify", "verify.source_run", "only public artifacts accept source run")
		}
	}
	if targetRun != "" && !kinds["overhead"] {
		return emitBlocked("verify", "verify.target_run", "only overhead artifacts accept target run")
	}
	if len(rawSourceRoots) > 0 && !acceptsSourceRoots(kinds) {
		return emitBlocked("verify", "verify.source_root", "only comparison/engine-comparison accept source roots")
	}
	remaps, err := parseVerifySourceRoots(rawSourceRoots)
	if err != nil {
		return handleContractOrIOError("verify", err)
	}
	hasRoots, ctx := len(remaps) > 0, context.Background()

	switch {
	case kinds["plan"]:
		return verifyPlanArtifact(target, isFile)
	case kinds["batch"]:
		return verifyBatchTarget(target)
	case kinds["run"]:
		res, vErr := analysis.VerifyRun(target)
		if vErr != nil {
			return handleVerifyError(vErr, hasRoots)
		}
		return emitResult(res.ExitCode, commandResult{
			Command: "verify", Status: res.Status, Completeness: res.Completeness,
			Limitations: res.Limitations, Details: res.Details,
		})
	case kinds["engine-fit"]:
		res, vErr := reporting.VerifyEngineFit(ctx, target)
		if vErr != nil {
			return handleVerifyError(vErr, hasRoots)
		}
		details := cloneTopMap(res.Details)
		details["artifact_type"] = "engine-fit"
		evDir := res.EvidenceDir
		return emitResult(res.ExitCode, commandResult{
			Command: "verify", Status: res.Status, Completeness: res.Completeness,
			EvidenceDir: &evDir, Limitations: []string{}, Details: details,
		})
	case kinds["studio-report"]:
		return handleVerifyError(evidence.NewEvidenceError("studio_report_not_verifiable"), hasRoots)
	case kinds["legacy-report"] && !kinds["comparison"]:
		return handleVerifyError(verifyLegacyReport(target), hasRoots)
	}

	if err := checkVerifyMarkers(target, kinds); err != nil {
		return handleVerifyError(err, hasRoots)
	}
	switch {
	case kinds["comparison"]:
		details, vErr := reporting.VerifyComparison(ctx, target, remaps)
		return emitVerifiedArtifact("comparison", details, vErr, hasRoots)
	case kinds["engine-comparison"]:
		details, vErr := reporting.VerifyEngineComparisonV2(ctx, target, remaps)
		return emitVerifiedArtifact("engine-comparison", details, vErr, hasRoots)
	case kinds["repeat"]:
		details, vErr := reporting.VerifyRepeatSummary(ctx, target)
		return emitVerifiedArtifact("repeat", details, vErr, hasRoots)
	case kinds["rescore"]:
		details, vErr := reporting.VerifyRescore(target, sourceRun, remaps)
		return emitVerifiedArtifact("rescore", details, vErr, hasRoots)
	case kinds["export"]:
		details, vErr := reporting.VerifyExport(target, sourceRun, remaps)
		return emitVerifiedArtifact("export", details, vErr, hasRoots)
	case kinds["public"]:
		return verifyPublicArtifact(ctx, target, sourceRun, loadedCfg)
	case kinds["overhead"]:
		result, vErr := reporting.ReadOverhead(ctx, target, reporting.ReadOverheadOptions{TargetPath: targetRun})
		if vErr != nil {
			return handleVerifyError(vErr, hasRoots)
		}
		code, status, completeness := reporting.OverheadCheckExitCode(result), "not_passed", "incomplete"
		if code == exitOK {
			status = "passed"
		}
		if s, _ := result["status"].(string); s == "evaluated" {
			completeness = "complete"
		}
		details := cloneTopMap(result)
		details["artifact_type"] = "overhead"
		evDir := target
		return emitResult(code, commandResult{
			Command: "verify", Status: status, Completeness: completeness,
			EvidenceDir: &evDir, Limitations: stringSliceFromAny(result["limitations"]), Details: details,
		})
	case kinds["extension"]:
		summary, vErr := reporting.VerifyExtensionPacket(ctx, target, nil)
		if vErr != nil {
			return handleVerifyError(vErr, hasRoots)
		}
		details := cloneTopMap(summary)
		details["artifact_type"] = "extension"
		evDir := target
		return emitResult(exitOK, commandResult{
			Command: "verify", Status: "verified", Completeness: "complete",
			EvidenceDir: &evDir, Limitations: []string{}, Details: details,
		})
	default:
		return handleVerifyError(evidence.NewEvidenceError("unsupported_verify_artifact"), hasRoots)
	}
}

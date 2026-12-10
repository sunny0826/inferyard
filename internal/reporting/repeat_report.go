package reporting

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"inferyard/internal/analysis"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

const repeatSummaryKind = "frozen_repeat_summary.phase2.v1"

// WriteRepeatSummary derives repetition-summary.json, plan.json, and analysis-NNNN.json from one
// frozen batch directory without modifying source evidence,
// matching cli/src/inferyard/reporting/comparison_report.py:write_repetition_summary.
func WriteRepeatSummary(ctx context.Context, batchDir, outDir string) (map[string]any, error) {
	return WriteRepeatSummaryWithVersion(ctx, batchDir, outDir, defaultToolVersion)
}

// WriteRepeatSummaryWithVersion derives repetition-summary.json using an explicit tool version string
// for tool_source_sha256 (defaulting to defaultToolVersion when empty).
func WriteRepeatSummaryWithVersion(
	ctx context.Context,
	batchDir, outDir, toolVersion string,
) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if toolVersion == "" {
		toolVersion = defaultToolVersion
	}
	root, err := evidence.ResolvePath(batchDir)
	if err != nil {
		return nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	planPath, err := evidence.LocalFile(root, "frozen-plan/plan.json")
	if err != nil {
		return nil, err
	}
	frozen, err := config.ReadFrozenPlan(planPath)
	if err != nil {
		return nil, err
	}
	batchPath, err := evidence.LocalFile(root, "batch.json")
	if err != nil {
		return nil, err
	}
	metadata, err := evidence.ReadJSONObject(batchPath)
	if err != nil {
		return nil, err
	}
	sv, okSV := strictInt(metadata["schema_version"])
	if !okSV || sv != analysis.SchemaVersion || !evidence.ValuesEqual(metadata["plan_sha256"], frozen.Plan["plan_sha256"]) {
		return nil, evidence.NewEvidenceError("batch_plan_identity_mismatch")
	}
	if err := evidence.ValidateBatchEnvelope(metadata, asString(frozen.Plan["plan_sha256"])); err != nil {
		return nil, err
	}

	hist, err := analysis.BatchHistory(ctx, root, frozen, analysis.BatchHistoryOptions{FullVerification: true})
	if err != nil {
		return nil, err
	}
	groups, err := analysis.ComputeRepetitionMetrics(frozen.Plan, hist.Trials)
	if err != nil {
		return nil, err
	}
	sourceRuns, err := repeatSourceRuns(hist.Root, hist.Runs)
	if err != nil {
		return nil, err
	}
	names, activeGroups := repeatAnalysisEntries(groups)
	producer := ToolSourceSHA256(toolVersion)

	result := map[string]any{
		"schema_version":     analysis.SchemaVersion,
		"kind":               repeatSummaryKind,
		"tool_source_sha256": producer,
		"plan_sha256":        frozen.Plan["plan_sha256"],
		"source_batch":       hist.Root,
		"source_runs":        sourceRuns,
		"groups":             groups,
		"analysis_files":     names,
		"limitations": []string{
			"derived_artifact_does_not_replace_source_runs",
			"performance_comparison_gate_pending",
		},
	}

	summaryBytes, err := canonicaljson.MarshalCompact(result)
	if err != nil {
		return nil, err
	}
	planBytes, err := canonicaljson.MarshalCompact(frozen.Plan)
	if err != nil {
		return nil, err
	}
	refs := []map[string]any{
		{"path": "repetition-summary.json", "sha256": evidence.SHA256Bytes(summaryBytes)},
		{"path": "plan.json", "sha256": evidence.SHA256Bytes(planBytes)},
	}
	files := map[string][]byte{
		"repetition-summary.json": summaryBytes,
		"plan.json":               planBytes,
	}
	defVers := asMap(asMap(frozen.Plan["experiment"])["definition_versions"])
	for i, name := range names {
		doc, err := analysis.MakeRepetitionAnalysis(activeGroups[i], hist.Trials, defVers, refs, producer)
		if err != nil {
			return nil, err
		}
		raw, err := canonicaljson.MarshalCompact(doc)
		if err != nil {
			return nil, err
		}
		files[name] = raw
	}
	if err := WriteFiles(outDir, []string{root}, files); err != nil {
		return nil, err
	}
	return result, nil
}

// VerifyRepeatSummary checks saved repetition-summary.json, plan.json, and analysis-NNNN.json
// against the unchanged frozen batch without writing,
// matching cli/src/inferyard/reporting/comparison_report.py:verify_repetition_summary.
func VerifyRepeatSummary(ctx context.Context, outDir string) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	summaryPath, err := evidence.LocalFile(outDir, "repetition-summary.json")
	if err != nil {
		return nil, err
	}
	saved, err := evidence.ReadJSONObject(summaryPath)
	if err != nil {
		return nil, err
	}
	sourceBatch, ok := saved["source_batch"].(string)
	if !ok || sourceBatch == "" {
		return nil, evidence.NewEvidenceError("invalid_source_locator")
	}
	root, err := evidence.ResolvePath(sourceBatch)
	if err != nil {
		return nil, evidence.NewEvidenceError("invalid_source_locator")
	}
	planPath, err := evidence.LocalFile(root, "frozen-plan/plan.json")
	if err != nil {
		return nil, err
	}
	frozen, err := config.ReadFrozenPlan(planPath)
	if err != nil {
		return nil, err
	}
	savedPlanPath, err := evidence.LocalFile(outDir, "plan.json")
	if err != nil {
		return nil, err
	}
	savedPlan, err := evidence.ReadJSON(savedPlanPath)
	if err != nil {
		return nil, err
	}
	if !canonicalEqual(savedPlan, frozen.Plan) || !evidence.ValuesEqual(saved["plan_sha256"], frozen.Plan["plan_sha256"]) {
		return nil, evidence.NewEvidenceError("repeat_analysis_plan_mismatch")
	}

	hist, err := analysis.BatchHistory(ctx, root, frozen, analysis.BatchHistoryOptions{FullVerification: true})
	if err != nil {
		return nil, err
	}
	groups, err := analysis.ComputeRepetitionMetrics(frozen.Plan, hist.Trials)
	if err != nil {
		return nil, err
	}
	if !canonicalEqual(groups, saved["groups"]) {
		return nil, evidence.NewEvidenceError("repeat_analysis_groups_changed")
	}
	sourceRuns, err := repeatSourceRuns(hist.Root, hist.Runs)
	if err != nil {
		return nil, err
	}
	if !canonicalEqual(sourceRuns, saved["source_runs"]) {
		return nil, evidence.NewEvidenceError("repeat_analysis_sources_changed")
	}

	refs := make([]map[string]any, 0, 2)
	for _, name := range []string{"repetition-summary.json", "plan.json"} {
		p, err := evidence.LocalFile(outDir, name)
		if err != nil {
			return nil, err
		}
		sha, _, err := evidence.SHA256File(p)
		if err != nil {
			return nil, err
		}
		refs = append(refs, map[string]any{"path": name, "sha256": sha})
	}
	names, activeGroups := repeatAnalysisEntries(groups)
	if !canonicalEqual(names, saved["analysis_files"]) {
		return nil, evidence.NewEvidenceError("repeat_analysis_inventory_changed")
	}

	producer := asString(saved["tool_source_sha256"])
	defVers := asMap(asMap(frozen.Plan["experiment"])["definition_versions"])
	for i, name := range names {
		aPath, err := evidence.LocalFile(outDir, name)
		if err != nil {
			return nil, err
		}
		aDoc, err := evidence.ReadJSONObject(aPath)
		if err != nil {
			return nil, err
		}
		if err := evidence.RequireCore(aDoc, "analysis"); err != nil {
			return nil, err
		}
		if err := validateAnalysisDoc(aDoc); err != nil {
			return nil, err
		}
		expected, err := analysis.MakeRepetitionAnalysis(activeGroups[i], hist.Trials, defVers, refs, producer)
		if err != nil {
			return nil, err
		}
		if !canonicalEqual(aDoc, expected) {
			return nil, evidence.NewEvidenceError("repeat_analysis_recomputation_mismatch")
		}
	}
	return map[string]any{
		"verified":    true,
		"analyses":    len(names),
		"source_runs": len(hist.Runs),
	}, nil
}

func repeatRunManifestSHA256(br *analysis.BatchRun) (string, error) {
	manifestPath := evidence.JoinRaw(br.Path, "manifest.json")
	info, err := os.Stat(manifestPath)
	if !br.Trial.ManifestSealed || err != nil || !info.Mode().IsRegular() {
		return "", evidence.NewEvidenceError("original_evidence_unsealed")
	}
	sha, _, err := evidence.SHA256File(manifestPath)
	if err != nil {
		return "", err
	}
	return sha, nil
}

func repeatSourceRuns(root string, runs []*analysis.BatchRun) ([]map[string]any, error) {
	out := make([]map[string]any, 0, len(runs))
	for _, br := range runs {
		rel, err := filepath.Rel(root, br.Path)
		if err != nil {
			return nil, evidence.NewEvidenceError("unsafe_evidence_path")
		}
		mSHA, err := repeatRunManifestSHA256(br)
		if err != nil {
			return nil, err
		}
		var eventsSHA any
		if br.Trial.HasEventsSHA256 {
			eventsSHA = br.Trial.EventsSHA256
		}
		out = append(out, map[string]any{
			"run_id":          br.Trial.Run["run_id"],
			"path":            rel,
			"manifest_sha256": mSHA,
			"events_sha256":   eventsSHA,
		})
	}
	return out, nil
}

func repeatAnalysisEntries(groups []map[string]any) ([]string, []map[string]any) {
	names := []string{}
	active := []map[string]any{}
	for i, g := range groups {
		if groupHasAnyRunID(g) {
			names = append(names, fmt.Sprintf("analysis-%04d.json", i))
			active = append(active, g)
		}
	}
	return names, active
}

func groupHasAnyRunID(group map[string]any) bool {
	if raw, ok := group["run_ids"].([]any); ok {
		for _, v := range raw {
			if s, okS := v.(string); okS && s != "" {
				return true
			}
		}
	}
	return false
}

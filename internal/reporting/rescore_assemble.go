package reporting

import (
	"sort"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func prepareRescoreParent(
	runRoot string,
	td *analysis.TrialData,
	original map[string]any,
	opts rescoreOptions,
	ctx *scoring.Context,
) (map[string]any, []map[string]any, error) {
	parent := original
	if opts.parent != nil {
		parent = deepCopyMap(opts.parent)
	}
	if opts.parentEvidence != nil {
		if err := checkSavedHashes(opts.parentEvidence); err != nil {
			return nil, nil, err
		}
	}
	if err := evidence.RequireCore(parent, "analysis"); err != nil {
		return nil, nil, err
	}
	if err := validateAnalysisDoc(parent); err != nil {
		return nil, nil, err
	}
	if !canonicalEqual(parent["source_runs"], original["source_runs"]) {
		return nil, nil, evidence.NewEvidenceError("rescore_parent_source_mismatch")
	}
	requests := deepCopyMapSlice(td.Requests)
	if opts.parentEvidence == nil {
		if !canonicalEqual(parent, original) {
			return nil, nil, evidence.NewEvidenceError("rescore_parent_evidence_required")
		}
		return parent, requests, nil
	}
	prev, err := replayLineageInternal(runRoot, opts.parentEvidence, opts.depth+1, ctx, opts.loaded, opts.canonicalPathOverride)
	if err != nil {
		return nil, nil, err
	}
	if !canonicalEqual(parent, prev["analysis.json"]) {
		return nil, nil, evidence.NewEvidenceError("rescore_parent_analysis_mismatch")
	}
	prevRec := asMap(prev["rescore.json"])
	scores := map[any]any{}
	for _, ch := range asMapSlice(prevRec["changes"]) {
		scores[ch["request_id"]] = ch["new_score"]
	}
	for _, row := range requests {
		row["score"] = scores[row["request_id"]]
	}
	return parent, requests, nil
}

func resolveScorerDigest(savedRecord map[string]any, ctx *scoring.Context, scorerID string) (string, string, error) {
	if savedRecord == nil {
		id, err := resolveScorerVersion(ctx, scorerID)
		return id, "", err
	}
	val, ok := savedRecord["scorer_sha256"].(string)
	if !ok || !analysis.IsHex(val, 64) {
		return "", "", evidence.NewEvidenceError("rescore_scorer_identity_changed")
	}
	return val, val, nil
}

func assembleRescoreFiles(
	td *analysis.TrialData,
	original, parent map[string]any,
	rows []map[string]any,
	record map[string]any,
	parentEvidence map[string]any,
) (map[string]any, error) {
	recHash, err := canonicalDigest(record)
	if err != nil {
		return nil, err
	}
	aid := "rescore-" + recHash[:32]
	record["analysis_id"] = aid
	recFullSHA, err := canonicalDigest(record)
	if err != nil {
		return nil, err
	}
	parentSHA, err := canonicalDigest(parent)
	if err != nil {
		return nil, err
	}
	evRefs := []map[string]any{
		{"path": "rescore.json", "sha256": recFullSHA},
		{"path": "parent-analysis.json", "sha256": parentSHA},
	}
	if parentEvidence != nil {
		evRefs = append(evRefs, map[string]any{
			"path":   "parent-lineage.json",
			"sha256": record["parent_lineage_sha256"],
		})
	}
	runCopy := deepCopyMap(td.Run)
	defVers := deepCopyMap(asMap(runCopy["definition_versions"]))
	defVers["scoring"] = record["scorer_id"]
	runCopy["definition_versions"] = defVers

	var workloadID string
	for _, t := range asMapSlice(td.Plan["trials"]) {
		if t["trial_id"] == runCopy["trial_id"] {
			workloadID = asString(t["workload_id"])
			break
		}
	}
	_, repeated := td.Summary["duration"]
	obs, err := analysis.NewObservations(runCopy, workloadID, evRefs, asString(td.Summary["completeness"]) == "complete")
	if err != nil {
		return nil, err
	}
	if !repeated {
		if err := recordQualityObservations(td.Bundle, rows, obs); err != nil {
			return nil, err
		}
	}
	limitations := []string{"quality_only_revision_execution_unchanged", "same_frozen_tasks_and_answer_policy"}
	if repeated {
		limitations = append(limitations, "duration_scores_are_repeated_probes_not_whole_bundle")
	}
	analysisDoc := deepCopyMap(original)
	analysisDoc["analysis_id"] = aid
	analysisDoc["parent_analysis_id"] = parent["analysis_id"]
	analysisDoc["reason"] = record["reason"]
	analysisDoc["definition_versions"] = defVers
	analysisDoc["scorer_id"] = record["scorer_id"]
	analysisDoc["scorer_sha256"] = record["scorer_sha256"]
	analysisDoc["metrics"] = obs.Items
	analysisDoc["limitations"] = limitations

	if err := evidence.RequireCore(analysisDoc, "analysis"); err != nil {
		return nil, err
	}
	if err := validateAnalysisDoc(analysisDoc); err != nil {
		return nil, err
	}
	files := map[string]any{
		"analysis.json":        analysisDoc,
		"rescore.json":         record,
		"parent-analysis.json": parent,
	}
	if parentEvidence != nil {
		linCopy := make(map[string]any, len(parentEvidence))
		for k, v := range parentEvidence {
			linCopy[k] = v
		}
		files["parent-lineage.json"] = linCopy
	}
	return files, nil
}

func recordQualityObservations(bundle map[string]any, rows []map[string]any, obs *analysis.Observations) error {
	byID := map[string]map[string]any{}
	for _, c := range asMapSlice(bundle["cases"]) {
		byID[asString(c["case_id"])] = c
	}
	catSet := map[string]bool{}
	for _, r := range rows {
		catSet[asString(r["category"])] = true
	}
	cats := make([]string, 0, len(catSet))
	for cat := range catSet {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	for _, cat := range cats {
		sel := make([]map[string]any, 0)
		selCases := make([]map[string]any, 0)
		for _, r := range rows {
			if asString(r["category"]) == cat {
				sel = append(sel, r)
				selCases = append(selCases, byID[asString(r["case_id"])])
			}
		}
		if err := analysis.QualityObservations(obs, selCases, sel, cat); err != nil {
			return err
		}
	}
	return nil
}

func toTypedFilesMap(files map[string]any) map[string]map[string]any {
	out := make(map[string]map[string]any, len(files))
	for k, v := range files {
		out[k] = asMap(v)
	}
	return out
}

package reporting

import (
	"bytes"
	"os"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

// ReadRevision loads analysis.json, rescore.json, parent-analysis.json (and parent-lineage.json
// when referenced) from a rescore output directory, matching rescore.py:read_revision.
func ReadRevision(outDir string) (map[string]any, error) {
	recPath, err := evidence.LocalFile(outDir, "rescore.json")
	if err != nil {
		return nil, err
	}
	rec, err := evidence.ReadJSONObject(recPath)
	if err != nil {
		return nil, err
	}
	sv, okS := strictInt(rec["schema_version"])
	fv, okF := strictInt(rec["format_version"])
	if !okS || sv != analysis.SchemaVersion || !okF || fv != 1 {
		return nil, evidence.NewEvidenceError("unsupported_rescore_format")
	}
	names := []string{"analysis.json", "rescore.json", "parent-analysis.json"}
	if _, hasLin := rec["parent_lineage_sha256"]; hasLin {
		names = append(names, "parent-lineage.json")
	}
	files := make(map[string]any, len(names))
	for _, name := range names {
		p, err := evidence.LocalFile(outDir, name)
		if err != nil {
			return nil, err
		}
		doc, err := evidence.ReadJSONObject(p)
		if err != nil {
			return nil, err
		}
		files[name] = doc
	}
	return files, nil
}

// ReplayLineage replays a saved rescore lineage bundle up to depth 16,
// matching cli/src/inferyard/reporting/rescore.py:replay_lineage.
func ReplayLineage(runRoot string, files map[string]any, depth int) (map[string]any, error) {
	return replayLineageInternal(runRoot, files, depth, nil, nil, "")
}

func replayLineageInternal(
	runRoot string,
	files map[string]any,
	depth int,
	ctx *scoring.Context,
	loaded *analysis.TrialData,
	canonicalPathOverride string,
) (map[string]any, error) {
	if depth > maxRescoreLineageDepth {
		return nil, evidence.NewEvidenceError("rescore_lineage_depth_exceeded")
	}
	if files == nil {
		return nil, evidence.NewEvidenceError("rescore_parent_evidence_missing")
	}
	for _, reqName := range []string{"analysis.json", "rescore.json", "parent-analysis.json"} {
		if _, ok := files[reqName]; !ok {
			return nil, evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
	}
	if err := checkSavedHashes(files); err != nil {
		return nil, err
	}
	rec := asMap(files["rescore.json"])
	expected, err := buildRescoreInternal(runRoot, asString(rec["scorer_id"]), asString(rec["reason"]), rescoreOptions{
		parent:                asMap(files["parent-analysis.json"]),
		producer:              asString(rec["producer"]),
		parentEvidence:        asMap(files["parent-lineage.json"]),
		depth:                 depth,
		ctx:                   ctx,
		loaded:                loaded,
		savedRecord:           rec,
		canonicalPathOverride: canonicalPathOverride,
	})
	if err != nil {
		return nil, err
	}
	if !canonicalEqual(files, expected) {
		return nil, evidence.NewEvidenceError("rescore_parent_recomputation_mismatch")
	}
	return expected, nil
}

func checkSavedHashes(files map[string]any) error {
	rec := asMap(files["rescore.json"])
	analysisDoc := asMap(files["analysis.json"])
	parent := asMap(files["parent-analysis.json"])
	if rec == nil || analysisDoc == nil || parent == nil {
		return evidence.NewEvidenceError("rescore_parent_evidence_missing")
	}
	metrics, okMetrics := sliceOfAnyMaps(analysisDoc["metrics"])
	if !okMetrics {
		return evidence.NewEvidenceError("rescore_parent_evidence_missing")
	}
	recWithoutID := make(map[string]any, len(rec))
	for k, v := range rec {
		if k != "analysis_id" {
			recWithoutID[k] = v
		}
	}
	recDig, err := canonicalDigest(recWithoutID)
	if err != nil {
		return evidence.NewEvidenceError("rescore_parent_evidence_missing")
	}
	aid := "rescore-" + recDig[:32]
	if rec["analysis_id"] != aid || analysisDoc["analysis_id"] != aid {
		return evidence.NewEvidenceError("rescore_recomputation_mismatch")
	}
	if rec["parent_analysis_id"] != parent["analysis_id"] {
		return evidence.NewEvidenceError("rescore_parent_analysis_mismatch")
	}
	hashes := make(map[string]string, len(files))
	for name, doc := range files {
		dig, err := canonicalDigest(doc)
		if err != nil {
			return evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
		hashes[name] = dig
	}
	for _, m := range metrics {
		refs, okRefs := sliceOfAnyMaps(m["evidence_refs"])
		if !okRefs {
			return evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
		for _, ref := range refs {
			p, okP := ref["path"].(string)
			if !okP || !analysis.IsHex(ref["sha256"], 64) {
				return evidence.NewEvidenceError("rescore_parent_evidence_missing")
			}
			if h, exists := hashes[p]; exists && h != asString(ref["sha256"]) {
				return evidence.NewEvidenceError("rescore_parent_recomputation_mismatch")
			}
		}
	}
	if expectedLinSHA, hasLin := rec["parent_lineage_sha256"]; hasLin {
		linDoc := files["parent-lineage.json"]
		if linDoc == nil {
			return evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
		actualLinSHA, err := canonicalDigest(linDoc)
		if err != nil || actualLinSHA != expectedLinSHA {
			return evidence.NewEvidenceError("rescore_parent_recomputation_mismatch")
		}
	}
	for _, doc := range []map[string]any{analysisDoc, parent} {
		if err := evidence.RequireCore(doc, "analysis"); err != nil {
			return evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
		if err := validateAnalysisDoc(doc); err != nil {
			return evidence.NewEvidenceError("rescore_parent_evidence_missing")
		}
	}
	return nil
}

// VerifyRescore replays a rescore directory (including chained parent lineage up to depth 16)
// and verifies byte-for-byte equality of every saved artifact, matching rescore.py:verify_rescore.
func VerifyRescore(rescoreDir string, sourceRun string, sourceRemaps [][2]string) (map[string]any, error) {
	files, err := ReadRevision(rescoreDir)
	if err != nil {
		return nil, err
	}
	rec := asMap(files["rescore.json"])
	if err := checkSavedHashes(files); err != nil {
		return nil, err
	}
	savedSource := asMap(rec["source"])
	savedPath := asString(savedSource["path"])
	if savedPath == "" {
		return nil, evidence.NewEvidenceError("rescore_parent_evidence_missing")
	}
	targetRun, relocated, err := resolveSourceTarget(savedPath, sourceRun, sourceRemaps)
	if err != nil {
		return nil, err
	}
	override := ""
	if relocated {
		override = savedPath
	}
	expected, err := buildRescoreInternal(targetRun, asString(rec["scorer_id"]), asString(rec["reason"]), rescoreOptions{
		parent:                asMap(files["parent-analysis.json"]),
		producer:              asString(rec["producer"]),
		parentEvidence:        asMap(files["parent-lineage.json"]),
		savedRecord:           rec,
		canonicalPathOverride: override,
	})
	if err != nil {
		return nil, err
	}
	for name, doc := range expected {
		p, err := evidence.LocalFile(rescoreDir, name)
		if err != nil {
			return nil, err
		}
		onDisk, err := os.ReadFile(p)
		if err != nil {
			return nil, evidence.NewEvidenceError("rescore_recomputation_mismatch")
		}
		wantBytes, err := canonicaljson.MarshalCompact(doc)
		if err != nil || !bytes.Equal(onDisk, wantBytes) {
			return nil, evidence.NewEvidenceError("rescore_recomputation_mismatch")
		}
	}
	expectedAnalysis := asMap(expected["analysis.json"])
	return map[string]any{
		"verified":    true,
		"analysis_id": expectedAnalysis["analysis_id"],
		"requests":    len(asMapSlice(rec["changes"])),
	}, nil
}

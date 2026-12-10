package reporting

import (
	"bytes"
	"os"
	"path/filepath"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

// TrialAnalysis builds the original-scoring analysis.json document for a sealed trial run,
// matching cli/src/inferyard/reporting/export.py:trial_analysis.
func TrialAnalysis(runRoot, toolVersion string) (map[string]any, error) {
	doc, _, err := trialAnalysisWithProducer(runRoot, ToolSourceSHA256(toolVersion), nil, "")
	return doc, err
}

func trialAnalysisWithProducer(
	runRoot, producer string,
	loaded *analysis.TrialData,
	canonicalPathOverride string,
) (map[string]any, map[string]any, error) {
	td := loaded
	if td == nil {
		var err error
		td, err = analysis.ComparisonInput(runRoot, false)
		if err != nil {
			return nil, nil, err
		}
	}
	source := deepCopyMap(td.SourceRef)
	if canonicalPathOverride != "" {
		source["path"] = canonicalPathOverride
	}
	if source["manifest_sha256"] == nil {
		return nil, nil, evidence.NewEvidenceError("analysis_requires_sealed_source")
	}
	identity, err := canonicalDigest(map[string]any{"source": source, "producer": producer})
	if err != nil {
		return nil, nil, err
	}
	answerPolicySHA, err := canonicalDigest(td.Bundle["answer_policy"])
	if err != nil {
		return nil, nil, err
	}
	defVers := asMap(td.Run["definition_versions"])
	analysisDoc := map[string]any{
		"schema_version": analysis.SchemaVersion,
		"analysis_id":    "trial-" + identity[:32],
		"source_runs": []map[string]any{
			{"run_id": source["run_id"], "manifest_sha256": source["manifest_sha256"]},
		},
		"parent_analysis_id":   nil,
		"reason":               "offline_original_scoring_reduction",
		"definition_versions":  defVers,
		"scorer_id":            defVers["scoring"],
		"scorer_sha256":        td.Selection["scorer_sha256"],
		"answer_policy_sha256": answerPolicySHA,
		"metrics":              asMapSlice(td.Summary["metric_observations"]),
		"limitations": []string{
			"local_export_not_public_redacted_package",
			"original_scoring_not_rescored",
		},
	}
	if err := evidence.RequireCore(analysisDoc, "analysis"); err != nil {
		return nil, nil, err
	}
	if err := validateAnalysisDoc(analysisDoc); err != nil {
		return nil, nil, err
	}
	srcPath := asString(source["path"])
	return analysisDoc, map[string]any{
		"kind":     "trial",
		"path":     srcPath,
		"producer": producer,
	}, nil
}

// ExistingAnalysis reads, validates, and verifies metric evidence references for a saved analysis.json,
// matching cli/src/inferyard/reporting/export.py:existing_analysis.
func ExistingAnalysis(analysisPath string) (map[string]any, error) {
	doc, _, err := existingAnalysisWithSource(analysisPath, "")
	return doc, err
}

func existingAnalysisWithSource(analysisPath, canonicalPathOverride string) (map[string]any, map[string]any, error) {
	resolved, err := resolveAbsPath(analysisPath)
	if err != nil {
		return nil, nil, evidence.NewEvidenceError("invalid_json_evidence")
	}
	doc, err := evidence.ReadJSONObject(resolved)
	if err != nil {
		return nil, nil, err
	}
	if err := evidence.RequireCore(doc, "analysis"); err != nil {
		return nil, nil, err
	}
	if err := validateAnalysisDoc(doc); err != nil {
		return nil, nil, err
	}
	if err := analysis.VerifyMetricReferences(filepath.Dir(resolved), nil, asMapSlice(doc["metrics"])); err != nil {
		return nil, nil, err
	}
	sha, _, err := evidence.SHA256File(resolved)
	if err != nil {
		return nil, nil, err
	}
	srcPath := resolved
	if canonicalPathOverride != "" {
		srcPath = canonicalPathOverride
	}
	return doc, map[string]any{
		"kind":   "analysis",
		"path":   srcPath,
		"sha256": sha,
	}, nil
}

// WriteExport writes analysis.json, metrics.csv, metrics.md, and export.json (format_version: 1)
// from either a sealed run directory (runRoot) or an existing analysis file (analysisPath).
func WriteExport(runRoot, analysisPath, outDir, toolVersion string) (map[string]any, error) {
	if (runRoot == "") == (analysisPath == "") {
		return nil, &evidence.ContractError{Field: "export", Reason: "specify exactly one of runRoot or analysisPath"}
	}
	var (
		analysisDoc map[string]any
		source      map[string]any
		inputRoot   string
		err         error
	)
	if runRoot != "" {
		analysisDoc, source, err = trialAnalysisWithProducer(runRoot, ToolSourceSHA256(toolVersion), nil, "")
		inputRoot = runRoot
	} else {
		analysisDoc, source, err = existingAnalysisWithSource(analysisPath, "")
		inputRoot = filepath.Dir(analysisPath)
	}
	if err != nil {
		return nil, err
	}
	files, err := FormattedFiles(analysisDoc)
	if err != nil {
		return nil, err
	}
	fileHashes := make(map[string]any, len(files))
	for name, content := range files {
		fileHashes[name] = evidence.SHA256Bytes(content)
	}
	manifest := map[string]any{
		"format_version": 1,
		"analysis_id":    analysisDoc["analysis_id"],
		"source":         source,
		"files":          fileHashes,
		"limitations": []string{
			"local_private_export",
			"no_source_authentication_or_public_redaction",
			"evidence_references_resolve_against_original_source",
		},
	}
	manifestBytes, err := canonicaljson.MarshalCompact(manifest)
	if err != nil {
		return nil, err
	}
	allFiles := make(map[string][]byte, len(files)+1)
	for name, content := range files {
		allFiles[name] = content
	}
	allFiles["export.json"] = manifestBytes
	if err := WriteFiles(outDir, []string{inputRoot}, allFiles); err != nil {
		return nil, err
	}
	return manifest, nil
}

// VerifyExport recomputes and byte-verifies an export directory against its recorded source,
// matching cli/src/inferyard/reporting/export.py:verify_export.
func VerifyExport(exportDir string, sourceRun string, sourceRemaps [][2]string) (map[string]any, error) {
	manifestPath, err := evidence.LocalFile(exportDir, "export.json")
	if err != nil {
		return nil, err
	}
	saved, err := evidence.ReadJSONObject(manifestPath)
	if err != nil {
		return nil, err
	}
	source := asMap(saved["source"])
	fmtVer, okFmt := strictInt(saved["format_version"])
	kind := asString(source["kind"])
	if !okFmt || fmtVer != 1 || (kind != "trial" && kind != "analysis") {
		return nil, evidence.NewEvidenceError("unsupported_export_format")
	}
	savedPath := asString(source["path"])
	if savedPath == "" {
		return nil, evidence.NewEvidenceError("unsupported_export_format")
	}

	var (
		analysisDoc map[string]any
		actual      map[string]any
	)
	if kind == "trial" {
		targetPath, relocated, err := resolveSourceTarget(savedPath, sourceRun, sourceRemaps)
		if err != nil {
			return nil, err
		}
		override := ""
		if relocated {
			override = savedPath
		}
		analysisDoc, actual, err = trialAnalysisWithProducer(targetPath, asString(source["producer"]), nil, override)
		if err != nil {
			return nil, err
		}
	} else {
		targetPath, relocated, err := resolveAnalysisTarget(savedPath, sourceRun, sourceRemaps)
		if err != nil {
			return nil, err
		}
		override := ""
		if relocated {
			override = savedPath
		}
		analysisDoc, actual, err = existingAnalysisWithSource(targetPath, override)
		if err != nil {
			return nil, err
		}
	}

	files, err := FormattedFiles(analysisDoc)
	if err != nil {
		return nil, err
	}
	hashes := make(map[string]any, len(files))
	for name, content := range files {
		hashes[name] = evidence.SHA256Bytes(content)
	}
	if !canonicalEqual(actual, source) ||
		saved["analysis_id"] != analysisDoc["analysis_id"] ||
		!canonicalEqual(saved["files"], hashes) {
		return nil, evidence.NewEvidenceError("export_source_or_inventory_mismatch")
	}
	for name, content := range files {
		p, err := evidence.LocalFile(exportDir, name)
		if err != nil {
			return nil, err
		}
		onDisk, err := os.ReadFile(p)
		if err != nil || !bytes.Equal(onDisk, content) {
			return nil, evidence.NewEvidenceError("export_recomputation_mismatch")
		}
	}
	return map[string]any{
		"verified":    true,
		"analysis_id": analysisDoc["analysis_id"],
		"metric_rows": len(asMapSlice(analysisDoc["metrics"])),
	}, nil
}

func resolveSourceTarget(savedPath, sourceOverride string, remaps [][2]string) (string, bool, error) {
	if sourceOverride != "" {
		resolved, err := resolveAbsPath(sourceOverride)
		if err != nil {
			return "", false, evidence.NewEvidenceError("invalid_source_locator")
		}
		return resolved, true, nil
	}
	if len(remaps) > 0 {
		remapped, err := evidence.ResolveSource(savedPath, remaps)
		if err != nil {
			return "", false, err
		}
		return remapped, remapped != savedPath, nil
	}
	return savedPath, false, nil
}

func resolveAnalysisTarget(savedPath, sourceOverride string, remaps [][2]string) (string, bool, error) {
	if sourceOverride != "" {
		resolved, err := resolveAbsPath(sourceOverride)
		if err != nil {
			return "", false, evidence.NewEvidenceError("invalid_source_locator")
		}
		if info, statErr := os.Lstat(resolved); statErr == nil && info.IsDir() {
			p, lErr := evidence.LocalFile(resolved, "analysis.json")
			if lErr != nil {
				return "", false, lErr
			}
			return p, true, nil
		}
		return resolved, true, nil
	}
	return resolveSourceTarget(savedPath, "", remaps)
}

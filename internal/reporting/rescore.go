package reporting

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

const maxRescoreLineageDepth = 16

// RescoreBundle holds all files assembled by BuildRescore.
type RescoreBundle struct {
	Analysis       map[string]any
	Record         map[string]any
	ParentAnalysis map[string]any
	ParentLineage  map[string]any
	Files          map[string]map[string]any
}

type rescoreOptions struct {
	parent                map[string]any
	producer              string
	parentEvidence        map[string]any
	depth                 int
	ctx                   *scoring.Context
	loaded                *analysis.TrialData
	savedRecord           map[string]any
	canonicalPathOverride string
}

func resolveScorerVersion(ctx *scoring.Context, version string) (string, error) {
	if version == "" {
		return "", evidence.NewEvidenceError("unsupported_rescore_version")
	}
	id, err := ctx.Identity(version)
	if err != nil {
		if errors.Is(err, scoring.ErrUnsupportedVer) {
			return "", evidence.NewEvidenceError("unsupported_rescore_version")
		}
		return "", err
	}
	return id, nil
}

func rescoreCompletedRow(
	row map[string]any,
	old map[string]any,
	policy map[string]any,
	ctx *scoring.Context,
	version string,
	identityVal string,
) (map[string]any, error) {
	content := asString(row["content"])
	cat := asString(row["category"])
	if (old != nil && asString(old["reason"]) == "redacted_scoring_input") || strings.Contains(content, "[REDACTED]") {
		return ctx.Missing(cat, "redacted_scoring_input", version)
	}
	scored, err := ctx.Score(asString(row["case_id"]), content, policy, version, asString(row["raw_finish_reason"]))
	if err != nil {
		if isEvidenceError(err) {
			return nil, err
		}
		return ctx.Missing(cat, "scorer_exception", version)
	}
	if asString(scored["category"]) != cat || asString(scored["scorer_sha256"]) != identityVal {
		return nil, evidence.NewEvidenceError("rescore_scorer_identity_mismatch")
	}
	return scored, nil
}

// RescoreRows re-scores completed request rows under the requested scorer version (phase2.v1/.v2/.v3),
// matching cli/src/inferyard/reporting/rescore.py:rescore_rows.
func RescoreRows(
	cases, requests []map[string]any,
	policy map[string]any,
	ctx *scoring.Context,
	version string,
	recordedIdentity string,
) ([]map[string]any, []map[string]any, error) {
	if ctx == nil {
		ctx = scoring.NewContext()
	}
	identityVal, err := resolveScorerVersion(ctx, version)
	if err != nil {
		return nil, nil, err
	}
	selected := map[string]bool{}
	for _, r := range requests {
		if asString(r["execution_state"]) == "completed" {
			selected[asString(r["case_id"])] = true
		}
	}
	selectedCases := make([]map[string]any, 0, len(selected))
	for _, c := range cases {
		if selected[asString(c["case_id"])] {
			selectedCases = append(selectedCases, c)
		}
	}
	if err := ctx.Prepare(selectedCases); err != nil {
		return nil, nil, err
	}

	rows := make([]map[string]any, 0, len(requests))
	changes := make([]map[string]any, 0, len(requests))
	for _, req := range requests {
		row := deepCopyMap(req)
		old := req["score"]
		row["score"] = nil
		if asString(row["execution_state"]) == "completed" {
			scored, err := rescoreCompletedRow(row, asMap(old), policy, ctx, version, identityVal)
			if err != nil {
				return nil, nil, err
			}
			if recordedIdentity != "" {
				scored["scorer_sha256"] = recordedIdentity
			}
			row["score"] = scored
		}
		changes = append(changes, map[string]any{
			"request_id":      row["request_id"],
			"case_id":         row["case_id"],
			"execution_state": row["execution_state"],
			"old_score":       old,
			"new_score":       row["score"],
		})
		rows = append(rows, row)
	}
	return rows, changes, nil
}

// BuildRescore builds an offline rescore revision bundle for runRoot under scorerVersion (phase2.v1/.v2/.v3),
// supporting chained parentAnalysisPath lineage up to depth 16.
func BuildRescore(runRoot, scorerVersion, reason, parentAnalysisPath, toolVersion string) (*RescoreBundle, error) {
	var parent, lineage map[string]any
	if parentAnalysisPath != "" {
		pDoc, err := evidence.ReadJSONObject(parentAnalysisPath)
		if err != nil {
			return nil, err
		}
		parent = pDoc
		if parent["parent_analysis_id"] != nil {
			lin, err := ReadRevision(filepath.Dir(parentAnalysisPath))
			if err != nil {
				return nil, err
			}
			lineage = lin
		}
	}
	files, err := buildRescoreInternal(runRoot, scorerVersion, reason, rescoreOptions{
		parent:         parent,
		producer:       ToolSourceSHA256(toolVersion),
		parentEvidence: lineage,
	})
	if err != nil {
		return nil, err
	}
	return &RescoreBundle{
		Analysis:       asMap(files["analysis.json"]),
		Record:         asMap(files["rescore.json"]),
		ParentAnalysis: asMap(files["parent-analysis.json"]),
		ParentLineage:  asMap(files["parent-lineage.json"]),
		Files:          toTypedFilesMap(files),
	}, nil
}

// WriteRescore builds and atomically writes analysis.json, rescore.json, parent-analysis.json
// (and parent-lineage.json when chained) into outDir, returning the new analysis.json document.
func WriteRescore(runRoot, outDir, scorerVersion, reason, parentAnalysisPath, toolVersion string) (map[string]any, error) {
	bundle, err := BuildRescore(runRoot, scorerVersion, reason, parentAnalysisPath, toolVersion)
	if err != nil {
		return nil, err
	}
	encoded := make(map[string][]byte, len(bundle.Files))
	for name, doc := range bundle.Files {
		raw, err := canonicaljson.MarshalCompact(doc)
		if err != nil {
			return nil, err
		}
		encoded[name] = raw
	}
	inputs := []string{runRoot}
	if parentAnalysisPath != "" {
		inputs = append(inputs, filepath.Dir(parentAnalysisPath))
	}
	if err := WriteFiles(outDir, inputs, encoded); err != nil {
		return nil, err
	}
	return bundle.Analysis, nil
}

func buildRescoreInternal(runRoot, scorerID, reason string, opts rescoreOptions) (map[string]any, error) {
	ctx := opts.ctx
	if ctx == nil {
		ctx = scoring.NewContext()
	}
	if _, err := resolveScorerVersion(ctx, scorerID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(reason) == "" || utf8.RuneCountInString(reason) > 500 {
		return nil, evidence.NewEvidenceError("rescore_reason_required")
	}
	td := opts.loaded
	if td == nil {
		var err error
		td, err = analysis.ComparisonInput(runRoot, false)
		if err != nil {
			return nil, err
		}
	}
	source := deepCopyMap(td.SourceRef)
	if opts.canonicalPathOverride != "" {
		source["path"] = opts.canonicalPathOverride
	}
	if opts.savedRecord != nil && !canonicalEqual(opts.savedRecord["source"], source) {
		return nil, evidence.NewEvidenceError("rescore_parent_source_mismatch")
	}
	original, _, err := trialAnalysisWithProducer(runRoot, opts.producer, td, opts.canonicalPathOverride)
	if err != nil {
		return nil, err
	}
	opts.loaded = td
	parent, requests, err := prepareRescoreParent(runRoot, td, original, opts, ctx)
	if err != nil {
		return nil, err
	}
	scorerDigest, recordedID, err := resolveScorerDigest(opts.savedRecord, ctx, scorerID)
	if err != nil {
		return nil, err
	}
	rows, changes, err := RescoreRows(
		asMapSlice(td.Bundle["cases"]), requests, asMap(td.Bundle["answer_policy"]),
		ctx, scorerID, recordedID,
	)
	if err != nil {
		return nil, err
	}
	record := map[string]any{
		"schema_version":     analysis.SchemaVersion,
		"format_version":     1,
		"source":             source,
		"producer":           opts.producer,
		"scorer_id":          scorerID,
		"scorer_sha256":      scorerDigest,
		"reason":             reason,
		"parent_analysis_id": parent["analysis_id"],
		"changes":            changes,
	}
	if opts.parentEvidence != nil {
		linSHA, err := canonicalDigest(opts.parentEvidence)
		if err != nil {
			return nil, err
		}
		record["parent_lineage_sha256"] = linSHA
	}
	return assembleRescoreFiles(td, original, parent, rows, record, opts.parentEvidence)
}

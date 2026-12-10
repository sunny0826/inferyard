package reporting

import (
	"bytes"
	"context"
	"os"
	"unicode/utf8"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
)

var (
	engineV2LegacyProducerKeys  = map[string]bool{"tool_source_sha256": true, "template_sha256": true}
	engineV2CurrentProducerKeys = map[string]bool{"tool_source_sha256": true}
)

// VerifyEngineComparisonV2 verifies engine-comparison.json offline by checking presentation seals,
// rejecting retired v1/legacy v2 formats, rebuilding from referenced plan/batch, and comparing exact
// canonical JSON bytes, matching engine_comparison_v2_report.py:verify.
func VerifyEngineComparisonV2(
	ctx context.Context,
	root string,
	sourceRoots [][2]string,
) (map[string]any, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if err := evidence.CheckPresentationSeal(root, []string{engineComparisonResultFile, engineComparisonHTMLFile}); err != nil {
		return nil, err
	}
	resultPath, err := evidence.LocalFile(root, engineComparisonResultFile)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(resultPath)
	if err != nil {
		return nil, err
	}
	saved, err := decodeEngineV2Object(raw)
	if err != nil {
		return nil, err
	}
	_, hasFmt := saved["format_version"]
	if saved["definition"] != analysis.EngineComparisonV2Definition || !hasFmt {
		return nil, rejectEngineV2Legacy(saved)
	}
	if err := evidence.RequireCore(saved, "engine-comparison"); err != nil {
		return nil, err
	}
	if err := evidence.RequireVersion(saved, "format_version", []any{EngineComparisonV2FormatVersion}, "engine-comparison"); err != nil {
		return nil, err
	}
	savedSR, okSR := extractEngineV2SourceRuns(saved)
	if saved["definition"] != analysis.EngineComparisonV2Definition ||
		!engineV2MetadataValid(saved) ||
		!engineV2ProducerValid(saved, engineV2CurrentProducerKeys) ||
		!okSR {
		return nil, evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	if err := RequireOnlyFilesWithReason(root, []string{engineComparisonResultFile}, "engine_comparison_format_invalid"); err != nil {
		return nil, err
	}

	planPath, err := resolveSourceFrom(root, asString(asMap(saved["plan"])["path"]), sourceRoots)
	if err != nil {
		return nil, err
	}
	batchPath, err := resolveSourceFrom(root, asString(asMap(saved["batch"])["path"]), sourceRoots)
	if err != nil {
		return nil, err
	}
	expected, err := BuildEngineComparisonV2(ctx, planPath, batchPath, root, asMap(saved["producer"]))
	if err != nil {
		return nil, err
	}
	restoreEngineV2Paths(expected, saved)

	expSR := asMapSlice(expected["source_runs"])
	limit := min(len(expSR), len(savedSR))
	for i := range limit {
		if !evidence.ValuesEqual(expSR[i]["run_id"], savedSR[i]["run_id"]) {
			return nil, evidence.NewEvidenceError("engine_comparison_sources_mismatch")
		}
	}
	expBytes, err := canonicaljson.MarshalCompact(expected)
	if err != nil {
		return nil, err
	}
	savBytes, err := canonicaljson.MarshalCompact(saved)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	if !bytes.Equal(expBytes, savBytes) {
		return nil, evidence.NewEvidenceError("engine_comparison_recomputation_mismatch")
	}
	return map[string]any{
		"verified":          true,
		"source_runs":       len(savedSR),
		"sources_verified":  true,
		"semantic_verified": true,
	}, nil
}

func decodeEngineV2Object(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	val, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		return nil, evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	obj, ok := val.(map[string]any)
	if !ok {
		return nil, evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	return obj, nil
}

func engineV2ProducerValid(saved map[string]any, keys map[string]bool) bool {
	prod, ok := saved["producer"].(map[string]any)
	if !ok || !hasExactKeySet(prod, keys) {
		return false
	}
	for _, v := range prod {
		if !analysis.IsHex(v, 64) {
			return false
		}
	}
	return true
}

func engineV2MetadataValid(saved map[string]any) bool {
	plan, okP := saved["plan"].(map[string]any)
	batch, okB := saved["batch"].(map[string]any)
	_, okSR := saved["source_runs"].([]any)
	_, okC := saved["comparisons"].(map[string]any)
	if !okP || !okB || !okSR || !okC {
		return false
	}
	planPath, okPP := plan["path"].(string)
	batchPath, okBP := batch["path"].(string)
	return okPP && planPath != "" && okBP && batchPath != ""
}

func extractEngineV2SourceRuns(saved map[string]any) ([]map[string]any, bool) {
	items, ok := saved["source_runs"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]map[string]any, len(items))
	for i, item := range items {
		m, okM := item.(map[string]any)
		if !okM {
			return nil, false
		}
		if _, okID := m["run_id"].(string); !okID {
			return nil, false
		}
		out[i] = m
	}
	return out, true
}

func rejectEngineV2Legacy(saved map[string]any) error {
	if saved["definition"] == engineComparisonV1Def {
		sr, okSR := saved["source_runs"].([]any)
		if !okSR || len(sr) == 0 || !engineV2ProducerValid(saved, engineV2LegacyProducerKeys) {
			return evidence.NewEvidenceError("engine_comparison_format_invalid")
		}
		for _, item := range sr {
			if _, okM := item.(map[string]any); !okM {
				return evidence.NewEvidenceError("engine_comparison_format_invalid")
			}
		}
		return &evidence.UnsupportedFormatError{
			Artifact:          "engine-comparison",
			SavedVersion:      1,
			SupportedVersions: []int{EngineComparisonV2FormatVersion},
			Message:           "unsupported_format",
		}
	}
	sr, okSR := extractEngineV2SourceRuns(saved)
	if saved["definition"] != analysis.EngineComparisonV2Definition ||
		!engineV2MetadataValid(saved) ||
		!engineV2ProducerValid(saved, engineV2LegacyProducerKeys) ||
		!okSR || len(sr) == 0 {
		return evidence.NewEvidenceError("engine_comparison_format_invalid")
	}
	return &evidence.UnsupportedFormatError{
		Artifact:          "engine-comparison",
		SavedVersion:      nil,
		SupportedVersions: []int{EngineComparisonV2FormatVersion},
		Message:           "unsupported_format",
	}
}

func restoreEngineV2Paths(expected, saved any) {
	expMap, okEM := expected.(map[string]any)
	savMap, okSM := saved.(map[string]any)
	if okEM && okSM {
		for k, v := range expMap {
			sv, exists := savMap[k]
			if !exists {
				continue
			}
			if k == "path" {
				if _, ok1 := v.(string); ok1 {
					if ss, ok2 := sv.(string); ok2 {
						expMap[k] = ss
						continue
					}
				}
			}
			restoreEngineV2Paths(v, sv)
		}
		return
	}
	expSlice, okES := asGenericSlice(expected)
	savSlice, okSS := asGenericSlice(saved)
	if okES && okSS && len(expSlice) == len(savSlice) {
		for i := range expSlice {
			restoreEngineV2Paths(expSlice[i], savSlice[i])
		}
	}
}

func asGenericSlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, m := range s {
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

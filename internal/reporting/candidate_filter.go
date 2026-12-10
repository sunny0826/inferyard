package reporting

import (
	"bytes"
	"context"
	"path/filepath"
	"sort"
	"sync"

	jsonschema "github.com/santhosh-tekuri/jsonschema/v6"

	"inferyard/internal/analysis"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/schemas"
	"inferyard/internal/evidence"
)

const candidateFilterSpecSchemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "type": "object",
  "additionalProperties": false,
  "required": ["version", "reference", "candidates", "constraints"],
  "properties": {
    "version": {"const": 1},
    "reference": {"type": "string", "minLength": 1},
    "candidates": {
      "type": "array",
      "maxItems": 1000,
      "uniqueItems": true,
      "items": {"type": "string", "minLength": 1}
    },
    "constraints": {
      "type": "array",
      "minItems": 1,
      "maxItems": 100,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": [
          "metric_id", "statistic", "category", "error_category",
          "source", "unit", "definition_version", "operator", "threshold"
        ],
        "properties": {
          "metric_id": {"type": "string", "minLength": 1},
          "statistic": {"type": "string", "minLength": 1},
          "category": {"type": ["string", "null"]},
          "error_category": {"type": ["string", "null"]},
          "source": {"type": "string", "minLength": 1},
          "unit": {"type": "string", "minLength": 1},
          "definition_version": {"type": "string", "minLength": 1},
          "operator": {"enum": ["<=", ">="]},
          "threshold": {"type": "number"},
          "aggregation": {"enum": ["all_requests"]}
        }
      }
    },
    "comparisons": {
      "type": "object",
      "additionalProperties": {"type": "string", "minLength": 1}
    }
  }
}`

var (
	candidateFilterSchemaOnce sync.Once
	candidateFilterSchema     *jsonschema.Schema
	candidateFilterSchemaErr  error
	allRequestsResourceIDs    = map[string]bool{
		"C01": true, "C02": true, "C03": true, "C04": true,
		"C05": true, "C06": true, "C07": true, "C08": true,
	}
)

func compiledCandidateFilterSchema() (*jsonschema.Schema, error) {
	candidateFilterSchemaOnce.Do(func() {
		candidateFilterSchema, candidateFilterSchemaErr = schemas.CompileBytes(
			"urn:inferyard:schema:candidate_filter_spec",
			[]byte(candidateFilterSpecSchemaJSON),
		)
	})
	return candidateFilterSchema, candidateFilterSchemaErr
}

// ValidateCandidateFilterSpec validates a candidate filter spec against SPEC_SCHEMA (Draft 2020-12)
// and semantic threshold/comparison/aggregation checks,
// matching cli/src/inferyard/analysis/candidate_filter.py:validate_spec.
func ValidateCandidateFilterSpec(spec any) error {
	sch, err := compiledCandidateFilterSchema()
	if err != nil {
		return err
	}
	raw, err := canonicaljson.Marshal(spec, canonicaljson.Options{})
	if err != nil {
		if m, ok := spec.(map[string]any); ok {
			if hasNonFiniteThreshold(m) {
				return evidence.NewEvidenceError("candidate_filter_threshold_not_finite")
			}
		}
		return evidence.NewEvidenceError("candidate_filter_spec_invalid")
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return evidence.NewEvidenceError("candidate_filter_spec_invalid")
	}
	if err := sch.Validate(doc); err != nil {
		return evidence.NewEvidenceError("candidate_filter_spec_invalid")
	}

	m := spec.(map[string]any)
	constraints := asMapSlice(m["constraints"])
	for _, c := range constraints {
		if _, ok := strictFiniteFloat(c["threshold"]); !ok {
			return evidence.NewEvidenceError("candidate_filter_threshold_not_finite")
		}
	}
	if comps := asMap(m["comparisons"]); len(comps) > 0 {
		candSet := map[string]bool{}
		if candPaths, ok := toStringSlice(m["candidates"]); ok {
			for _, p := range candPaths {
				candSet[p] = true
			}
		}
		for k := range comps {
			if !candSet[k] {
				return evidence.NewEvidenceError("comparison_for_unknown_candidate")
			}
		}
	}
	for _, c := range constraints {
		if asString(c["aggregation"]) == "all_requests" &&
			(!allRequestsResourceIDs[asString(c["metric_id"])] || c["error_category"] != nil) {
			return evidence.NewEvidenceError("all_requests_requires_resource_metric_without_error_category")
		}
	}
	return nil
}

func hasNonFiniteThreshold(spec map[string]any) bool {
	for _, c := range asMapSlice(spec["constraints"]) {
		if f, ok := c["threshold"].(float64); ok {
			if _, fin := strictFiniteFloat(f); !fin {
				return true
			}
		}
	}
	return false
}

// FilterCandidates reads specPath, verifies the reference run, every candidate run, and any linked
// comparisons, evaluates all frozen constraints, and returns the candidates document together with
// the list of protected input paths for WriteFiles,
// matching cli/src/inferyard/application/candidates.py:filter_candidates + execute.
func FilterCandidates(ctx context.Context, specPath string) (map[string]any, []string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
	}
	resolvedSpec, err := evidence.ResolvePath(specPath)
	if err != nil {
		return nil, nil, evidence.NewEvidenceError("unsafe_evidence_path")
	}
	specRaw, err := evidence.ReadJSON(resolvedSpec)
	if err != nil {
		return nil, nil, err
	}
	if err := ValidateCandidateFilterSpec(specRaw); err != nil {
		return nil, nil, err
	}
	spec := specRaw.(map[string]any)
	base := filepath.Dir(resolvedSpec)

	refPath, err := resolveJoinedPath(base, asString(spec["reference"]))
	if err != nil {
		return nil, nil, err
	}
	referenceTD, err := analysis.ComparisonInput(refPath, false)
	if err != nil {
		return nil, nil, err
	}

	candPaths, _ := toStringSlice(spec["candidates"])
	constraints := asMapSlice(spec["constraints"])
	linkedMap := asMap(spec["comparisons"])

	candidates := make([]map[string]any, 0, len(candPaths))
	seen := make(map[string]bool, len(candPaths))
	for _, relPath := range candPaths {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
		}
		candPath, err := resolveJoinedPath(base, relPath)
		if err != nil {
			return nil, nil, err
		}
		candTD, err := analysis.ComparisonInput(candPath, false)
		if err != nil {
			return nil, nil, err
		}
		runID := asString(candTD.SourceRef["run_id"])
		if seen[runID] {
			return nil, nil, evidence.NewEvidenceError("duplicate_candidate_run")
		}
		seen[runID] = true

		comparison, err := analysis.CompareTrials(referenceTD, candTD, analysis.CompareTrialsOptions{})
		if err != nil {
			return nil, nil, err
		}
		if linkedRaw, hasLinked := linkedMap[relPath]; hasLinked && linkedRaw != nil {
			compRoot, err := resolveJoinedPath(base, asString(linkedRaw))
			if err != nil {
				return nil, nil, err
			}
			comparison, err = ReadVerifiedComparison(ctx, compRoot, nil)
			if err != nil {
				return nil, nil, err
			}
			for _, loc := range comparisonLocations(comparison) {
				resolvedLoc, err := resolveSourceFrom(compRoot, asString(loc["path"]), nil)
				if err != nil {
					return nil, nil, err
				}
				loc["path"] = resolvedLoc
			}
			expectedPair := []map[string]any{referenceTD.SourceRef, candTD.SourceRef}
			if !canonicalEqual(comparison["source_runs"], expectedPair) {
				return nil, nil, evidence.NewEvidenceError("candidate_comparison_sources_or_order_mismatch")
			}
		}

		entry := evaluateCandidate(candTD, comparison, constraints)
		entry["source"] = cloneMap(candTD.SourceRef)
		candidates = append(candidates, entry)
	}

	doc := candidateDocument(spec, cloneMap(referenceTD.SourceRef), candidates)
	protected := collectCandidateProtectedPaths(base, spec, candidates)
	return doc, protected, nil
}

// WriteFilteredCandidates filters candidates from specPath and writes candidates.json into outDir,
// matching cli/src/inferyard/application/candidates.py:execute.
func WriteFilteredCandidates(ctx context.Context, specPath, outDir string) (map[string]any, error) {
	result, protected, err := FilterCandidates(ctx, specPath)
	if err != nil {
		return nil, err
	}
	raw, err := canonicaljson.MarshalCompact(result)
	if err != nil {
		return nil, err
	}
	if err := WriteFiles(outDir, protected, map[string][]byte{"candidates.json": raw}); err != nil {
		return nil, err
	}
	return result, nil
}

func resolveJoinedPath(base, rel string) (string, error) {
	joined := evidence.JoinRaw(base, filepath.FromSlash(rel))
	resolved, err := evidence.ResolvePath(joined)
	if err != nil {
		return "", evidence.NewEvidenceError("unsafe_evidence_path")
	}
	return resolved, nil
}

func collectCandidateProtectedPaths(base string, spec map[string]any, candidates []map[string]any) []string {
	protected := []string{evidence.JoinRaw(base, filepath.FromSlash(asString(spec["reference"])))}
	if candPaths, ok := toStringSlice(spec["candidates"]); ok {
		for _, p := range candPaths {
			protected = append(protected, evidence.JoinRaw(base, filepath.FromSlash(p)))
		}
	}
	if comps := asMap(spec["comparisons"]); len(comps) > 0 {
		keys := make([]string, 0, len(comps))
		for k := range comps {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			protected = append(protected, evidence.JoinRaw(base, filepath.FromSlash(asString(comps[k]))))
		}
	}
	for _, cand := range candidates {
		comp := asMap(cand["comparison"])
		for _, proof := range asMapSlice(comp["performance_evidence"]) {
			if p := asString(asMap(proof["source"])["path"]); p != "" {
				protected = append(protected, evidence.JoinRaw(base, filepath.FromSlash(p)))
			}
		}
	}
	return protected
}

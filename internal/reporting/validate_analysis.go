package reporting

import (
	"math"
	"regexp"

	"inferyard/internal/analysis"
	"inferyard/internal/evidence"
)

var (
	identifierRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}$`)
	validLayers  = map[string]bool{
		"request": true, "process": true, "device": true,
		"engine": true, "host": true, "experiment": true,
	}
	validObsStatus = map[string]bool{
		"observed": true, "derived": true, "missing": true, "not_applicable": true,
	}
)

func validateAnalysisDoc(doc map[string]any) error {
	if doc == nil {
		return &evidence.ContractError{Field: "analysis", Reason: "must be object"}
	}
	allowed := map[string]bool{
		"schema_version": true, "analysis_id": true, "source_runs": true,
		"parent_analysis_id": true, "reason": true, "definition_versions": true,
		"scorer_id": true, "scorer_sha256": true, "answer_policy_sha256": true,
		"metrics": true, "limitations": true,
	}
	if len(doc) != len(allowed) {
		return &evidence.ContractError{Field: "analysis", Reason: "required or unexpected analysis fields"}
	}
	for k := range doc {
		if !allowed[k] {
			return &evidence.ContractError{Field: "analysis." + k, Reason: "unknown field"}
		}
	}
	if sv, ok := strictInt(doc["schema_version"]); !ok || sv != analysis.SchemaVersion {
		return &evidence.ContractError{Field: "analysis.schema_version", Reason: "unsupported schema version"}
	}
	aid := asString(doc["analysis_id"])
	if !identifierRe.MatchString(aid) {
		return &evidence.ContractError{Field: "analysis.analysis_id", Reason: "invalid identifier"}
	}
	if parent := doc["parent_analysis_id"]; parent != nil {
		pid, ok := parent.(string)
		if !ok || !identifierRe.MatchString(pid) || pid == aid {
			return &evidence.ContractError{Field: "analysis.parent_analysis_id", Reason: "invalid parent_analysis_id"}
		}
	}
	if r, ok := doc["reason"].(string); !ok || r == "" {
		return &evidence.ContractError{Field: "analysis.reason", Reason: "non-empty reason required"}
	}
	defVers := asMap(doc["definition_versions"])
	if len(defVers) != 3 {
		return &evidence.ContractError{Field: "analysis.definition_versions", Reason: "invalid definition_versions"}
	}
	for _, k := range []string{"measurement", "scoring", "comparison"} {
		if s, ok := defVers[k].(string); !ok || s == "" {
			return &evidence.ContractError{Field: "analysis.definition_versions." + k, Reason: "non-empty label required"}
		}
	}
	if !identifierRe.MatchString(asString(doc["scorer_id"])) ||
		!analysis.IsHex(doc["scorer_sha256"], 64) ||
		!analysis.IsHex(doc["answer_policy_sha256"], 64) {
		return &evidence.ContractError{Field: "analysis.scorer_id", Reason: "invalid scorer identity"}
	}
	srcRuns := asMapSlice(doc["source_runs"])
	if len(srcRuns) == 0 {
		return &evidence.ContractError{Field: "analysis.source_runs", Reason: "at least one source run required"}
	}
	sourceIDs := make(map[string]bool, len(srcRuns))
	for _, sr := range srcRuns {
		rid := asString(sr["run_id"])
		if len(sr) != 2 || !identifierRe.MatchString(rid) || !analysis.IsHex(sr["manifest_sha256"], 64) || sourceIDs[rid] {
			return &evidence.ContractError{Field: "analysis.source_runs", Reason: "invalid or duplicate source run"}
		}
		sourceIDs[rid] = true
	}
	if err := validateStringList(doc["limitations"], "analysis.limitations"); err != nil {
		return err
	}
	metrics, okM := sliceOfAnyMaps(doc["metrics"])
	if !okM {
		return &evidence.ContractError{Field: "analysis.metrics", Reason: "metrics array required"}
	}
	for _, m := range metrics {
		if err := validateMetricObservation(m, aid, sourceIDs); err != nil {
			return err
		}
	}
	return nil
}

func validateMetricObservation(m map[string]any, analysisID string, sourceIDs map[string]bool) error {
	if sv, ok := strictInt(m["schema_version"]); !ok || sv != analysis.SchemaVersion {
		return &evidence.ContractError{Field: "metric_observation.schema_version", Reason: "invalid schema_version"}
	}
	status := asString(m["status"])
	if !validObsStatus[status] || !validLayers[asString(m["layer"])] || !identifierRe.MatchString(asString(m["metric_id"])) {
		return &evidence.ContractError{Field: "metric_observation.status", Reason: "invalid observation header"}
	}
	if _, isAgg := m["analysis_id"]; isAgg {
		if asString(m["analysis_id"]) != analysisID {
			return &evidence.ContractError{Field: "analysis.metrics.analysis_id", Reason: "aggregate source binding mismatch"}
		}
		seen := map[string]bool{}
		if rawIDs, ok := toStringSlice(m["source_run_ids"]); !ok || len(rawIDs) == 0 {
			return &evidence.ContractError{Field: "metric_observation.source_run_ids", Reason: "source_run_ids required"}
		} else {
			for _, id := range rawIDs {
				if seen[id] || !sourceIDs[id] {
					return &evidence.ContractError{Field: "analysis.metrics.analysis_id", Reason: "aggregate source binding mismatch"}
				}
				seen[id] = true
			}
		}
	} else if !sourceIDs[asString(m["run_id"])] {
		return &evidence.ContractError{Field: "analysis.metrics.run_id", Reason: "unknown source run"}
	}
	absent := status == "missing" || status == "not_applicable"
	if absent != (m["value"] == nil) || absent != (m["missing_reason"] != nil) {
		return &evidence.ContractError{Field: "metric_observation.status", Reason: "value and missing reason disagree"}
	}
	if absent && asBool(m["comparison_eligible"]) {
		return &evidence.ContractError{Field: "metric_observation.comparison_eligible", Reason: "missing values not comparable"}
	}
	sc, okSC := strictInt(m["sample_count"])
	refs, okRefs := sliceOfAnyMaps(m["evidence_refs"])
	if !okSC || sc < 0 || !okRefs {
		return &evidence.ContractError{Field: "metric_observation", Reason: "invalid sample_count or evidence_refs"}
	}
	if !absent && (sc == 0 || len(refs) == 0) {
		return &evidence.ContractError{Field: "metric_observation", Reason: "observed value requires samples and evidence"}
	}
	for _, ref := range refs {
		if err := evidence.ValidateArtifactReference(ref, "metric_observation.evidence_refs"); err != nil {
			return err
		}
	}
	if (m["sampled_start_ns"] == nil) != (m["sampled_end_ns"] == nil) {
		return &evidence.ContractError{Field: "metric_observation.sampled_end_ns", Reason: "invalid observation interval"}
	}
	if m["sampled_start_ns"] != nil {
		s, okS := strictInt(m["sampled_start_ns"])
		e, okE := strictInt(m["sampled_end_ns"])
		if !okS || !okE || e < s {
			return &evidence.ContractError{Field: "metric_observation.sampled_end_ns", Reason: "invalid observation interval"}
		}
	}
	if m["coverage_ratio"] != nil && m["sampled_start_ns"] == nil {
		return &evidence.ContractError{Field: "metric_observation.coverage_ratio", Reason: "requires an observation interval"}
	}
	if (m["numerator"] == nil) != (m["denominator"] == nil) {
		return &evidence.ContractError{Field: "metric_observation.denominator", Reason: "rate requires both counts"}
	}
	if m["numerator"] != nil {
		num, okN := strictInt(m["numerator"])
		den, okD := strictInt(m["denominator"])
		if !okN || !okD || num < 0 || den < 0 || num > den || (den == 0 && m["value"] != nil) {
			return &evidence.ContractError{Field: "metric_observation.numerator", Reason: "invalid rate counts"}
		}
		if m["value"] != nil {
			vf, okV := strictFiniteFloat(m["value"])
			if !okV || math.Abs(vf-float64(num)/float64(den)) > 1e-9*math.Max(1.0, math.Abs(vf)) {
				return &evidence.ContractError{Field: "metric_observation.value", Reason: "inconsistent rate"}
			}
		}
	}
	return nil
}

func validateStringList(v any, field string) error {
	items, ok := toStringSlice(v)
	if !ok {
		return &evidence.ContractError{Field: field, Reason: "string list required"}
	}
	for _, s := range items {
		if s == "" {
			return &evidence.ContractError{Field: field, Reason: "non-empty strings required"}
		}
	}
	return nil
}

func toStringSlice(v any) ([]string, bool) {
	switch s := v.(type) {
	case []string:
		return s, true
	case []any:
		out := make([]string, len(s))
		for i, item := range s {
			str, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = str
		}
		return out, true
	default:
		return nil, false
	}
}

func sliceOfAnyMaps(v any) ([]map[string]any, bool) {
	switch s := v.(type) {
	case []map[string]any:
		return s, true
	case []any:
		out := make([]map[string]any, len(s))
		for i, item := range s {
			m, ok := item.(map[string]any)
			if !ok {
				return nil, false
			}
			out[i] = m
		}
		return out, true
	default:
		return nil, false
	}
}

package reporting

import (
	"math"
	"math/big"
	"regexp"
	"strings"
	"sync"

	"inferyard/internal/analysis"
	"inferyard/internal/catalogue"
	"inferyard/internal/evidence"
)

var (
	publicMissingReasons = map[string]bool{
		"quality_unscorable":      true,
		"latency_missing":         true,
		"failed":                  true,
		"arrival_capture_missing": true,
		"not_streaming":           true,
		"insufficient_blocks":     true,
	}

	publicMissingLimitRe = regexp.MustCompile(`\Amissing:([a-z_]+):([0-9]+)\z`)

	publicNumericKeys = []string{"value", "sample_count", "numerator", "denominator", "excluded", "coverage_ratio"}
	publicTextKeys    = []string{"metric_id", "definition_version", "statistic", "unit", "layer", "source", "status", "missing_reason"}

	publicRowKeys = map[string]bool{
		"observation_index": true, "value": true, "sample_count": true,
		"numerator": true, "denominator": true, "excluded": true, "coverage_ratio": true,
		"metric_id": true, "definition_version": true, "statistic": true, "unit": true,
		"layer": true, "source": true, "status": true, "missing_reason": true,
		"request_identity_sha256": true, "group": true, "limitations": true,
		"source_comparison_eligible": true, "public_comparison_authorized": true,
		"sampled_span_ns": true,
	}

	publicVocabularyOnce sync.Once
	publicVocabularySet  map[string]bool
	publicVocabularyErr  error
)

const publicBaseVocabularyWords = "" +
	"instruction extraction qa math classification structured performance " +
	"observed derived missing not_applicable experiment request engine process system " +
	"completion_rate timeout_rate failure_type_rate output_budget_exhaustion_rate " +
	"pass_rate whole_case_pass_rate macro_f1 request_value failed_first_event " +
	"min p50 p95 max within_request_min within_request_p50 within_request_p95 " +
	"within_request_max observed_max observed_min none_observed total_timeout " +
	"ratio count seconds ms ns bytes tokens tokens/s percent celsius Hz " +
	"phase2.v1 phase2.v2 zero_denominator no_samples insufficient_samples " +
	"no_valid_completed_samples request_not_completed sensor_evidence_unavailable " +
	"request_not_validly_executed source_changed no_sensor_samples_in_window " +
	"performance_task_without_quality_score client_monotonic_events " +
	"decoded_delta_arrivals performance_comparison_gate_pending " +
	"incomplete_trial_subset_only no_throttling_inference " +
	"sampled_extremum_not_instantaneous_peak " +
	"coverage_is_sample_span_not_continuous_observation nearest_rank.phase2.v1 " +
	"exploratory_p95 not_token_itl repeated_probes_not_independent_cases " +
	"requests_per_second goodput_per_second output_tokens_per_second token_itl " +
	"service_queue_delay pooled_min pooled_p50 pooled_p95 pooled_max " +
	"no_formal_requests terminal_window_unavailable no_completed_requests " +
	"output_token_counts_incomplete goodput_indeterminable quality_not_applicable " +
	"thresholds_not_preregistered arrival_capture_missing not_streaming " +
	"insufficient_blocks latency_missing quality_unscorable " +
	"no_token_level_event_source no_server_side_queue_events " +
	"throughput_comparison_gate_pending serial_trial_no_concurrency " +
	"sample_unit_is_block_interval_not_request arrival_timestamps_batched " +
	"endpoint.usage/completion_tokens_over_batch_window"

func publicVocabulary() (map[string]bool, error) {
	publicVocabularyOnce.Do(func() {
		vocab := make(map[string]bool, 160)
		for _, word := range strings.Fields(publicBaseVocabularyWords) {
			vocab[word] = true
		}
		metricsDoc, err := catalogue.Metrics()
		if err != nil {
			publicVocabularyErr = err
			return
		}
		for _, item := range asMapSlice(metricsDoc["items"]) {
			for _, k := range []string{"metric_id", "unit", "layer", "source"} {
				if s, ok := item[k].(string); ok {
					vocab[s] = true
				}
			}
		}
		publicVocabularySet = vocab
	})
	return publicVocabularySet, publicVocabularyErr
}

func publicIsReviewed(value string, vocab map[string]bool) bool {
	if vocab[value] {
		return true
	}
	match := publicMissingLimitRe.FindStringSubmatch(value)
	return len(match) == 3 && publicMissingReasons[match[1]]
}

func publicLabel(value any, vocab map[string]bool) (any, error) {
	if value == nil {
		return nil, nil
	}
	s, ok := value.(string)
	if !ok {
		return nil, evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	sha, err := canonicalDigest(s)
	if err != nil {
		return nil, err
	}
	reviewed := publicIsReviewed(s, vocab)
	var outVal any
	if reviewed {
		outVal = s
	}
	return map[string]any{
		"value":    outVal,
		"sha256":   sha,
		"redacted": !reviewed,
	}, nil
}

func publicSubtractNumbers(endVal, startVal any) (any, error) {
	if endI, ok1 := strictInt(endVal); ok1 {
		if startI, ok2 := strictInt(startVal); ok2 {
			diff := new(big.Int).Sub(big.NewInt(endI), big.NewInt(startI))
			if diff.IsInt64() {
				return diff.Int64(), nil
			}
			return diff, nil
		}
	}
	endF, ok1 := strictFiniteFloat(endVal)
	startF, ok2 := strictFiniteFloat(startVal)
	if !ok1 || !ok2 {
		return nil, evidence.NewEvidenceError("invalid_public_numeric_field")
	}
	diff := endF - startF
	if math.IsNaN(diff) || math.IsInf(diff, 0) {
		return nil, evidence.NewEvidenceError("invalid_public_numeric_field")
	}
	return diff, nil
}

func projectMetrics(rows []map[string]any) (map[string]any, error) {
	vocab, err := publicVocabulary()
	if err != nil {
		return nil, err
	}
	result := make([]map[string]any, len(rows))
	for i, row := range rows {
		out := make(map[string]any, 21)
		out["observation_index"] = i
		for _, k := range publicNumericKeys {
			nv, err := publicNumber(row[k])
			if err != nil {
				return nil, err
			}
			out[k] = nv
		}
		for _, k := range publicTextKeys {
			lbl, err := publicLabel(row[k], vocab)
			if err != nil {
				return nil, err
			}
			out[k] = lbl
		}
		if row["request_id"] != nil {
			sha, err := canonicalDigest(row["request_id"])
			if err != nil {
				return nil, err
			}
			out["request_identity_sha256"] = sha
		} else {
			out["request_identity_sha256"] = nil
		}
		grp := asMap(row["group"])
		var widSHA any
		if grp["workload_id"] != nil {
			sha, err := canonicalDigest(grp["workload_id"])
			if err != nil {
				return nil, err
			}
			widSHA = sha
		}
		catLbl, err := publicLabel(grp["category"], vocab)
		if err != nil {
			return nil, err
		}
		errCatLbl, err := publicLabel(grp["error_category"], vocab)
		if err != nil {
			return nil, err
		}
		out["group"] = map[string]any{
			"workload_identity_sha256": widSHA,
			"category":                 catLbl,
			"error_category":           errCatLbl,
		}
		lims, err := projectMetricLimitations(row["limitations"], vocab)
		if err != nil {
			return nil, err
		}
		out["limitations"] = lims
		out["source_comparison_eligible"] = row["comparison_eligible"]
		out["public_comparison_authorized"] = false
		if row["sampled_start_ns"] != nil && row["sampled_end_ns"] != nil {
			span, err := publicSubtractNumbers(row["sampled_end_ns"], row["sampled_start_ns"])
			if err != nil {
				return nil, err
			}
			out["sampled_span_ns"] = span
		} else {
			out["sampled_span_ns"] = nil
		}
		result[i] = out
	}
	return map[string]any{
		"projection_version": "public-metrics.v1",
		"observation_count":  len(result),
		"observations":       result,
		"limitations": []string{
			"labels_outside_reviewed_vocabulary_are_redacted_with_hash",
			"hashes_are_linkable_not_anonymity_guarantees",
			"absolute_clock_values_and_raw_evidence_references_omitted",
			"source_eligibility_is_not_public_pair_comparison_authorization",
		},
	}, nil
}

func projectMetricLimitations(raw any, vocab map[string]bool) ([]any, error) {
	items := make([]any, 0)
	switch s := raw.(type) {
	case []string:
		for _, v := range s {
			lbl, err := publicLabel(v, vocab)
			if err != nil {
				return nil, err
			}
			items = append(items, lbl)
		}
	case []any:
		for _, v := range s {
			lbl, err := publicLabel(v, vocab)
			if err != nil {
				return nil, err
			}
			items = append(items, lbl)
		}
	}
	return items, nil
}

func validatePublicLabel(value any, vocab map[string]bool) error {
	if value == nil {
		return nil
	}
	m, ok := value.(map[string]any)
	if !ok || !hasExactMapKeys(m, []string{"value", "sha256", "redacted"}) {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	sha, okHex := m["sha256"].(string)
	redacted, okRed := m["redacted"].(bool)
	if !okHex || !analysis.IsHex(sha, 64) || !okRed {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	if redacted {
		if m["value"] != nil {
			return evidence.NewEvidenceError("public_metrics_inconsistent")
		}
		return nil
	}
	s, okStr := m["value"].(string)
	if !okStr || !publicIsReviewed(s, vocab) {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	dig, err := canonicalDigest(s)
	if err != nil || dig != sha {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	return nil
}

func validatePublicMetrics(raw any) error {
	vocab, err := publicVocabulary()
	if err != nil {
		return err
	}
	metrics, ok := raw.(map[string]any)
	if !ok || metrics["projection_version"] != "public-metrics.v1" {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	rows, okRows := metrics["observations"].([]any)
	obsCount, okCount := strictInt(metrics["observation_count"])
	if !okRows || !okCount || obsCount != int64(len(rows)) {
		return evidence.NewEvidenceError("public_metrics_inconsistent")
	}
	for i, rawRow := range rows {
		if err := validatePublicMetricRow(i, rawRow, vocab); err != nil {
			return err
		}
	}
	return nil
}

func validatePublicMetricRow(i int, rawRow any, vocab map[string]bool) error {
	bad := evidence.NewEvidenceError("public_metrics_inconsistent")
	row, ok := rawRow.(map[string]any)
	if !ok || !hasExactKeySet(row, publicRowKeys) {
		return bad
	}
	obsIdx, okIdx := strictInt(row["observation_index"])
	if !okIdx || obsIdx != int64(i) {
		return bad
	}
	for _, k := range append(append([]string(nil), publicNumericKeys...), "sampled_span_ns") {
		if row[k] != nil && !analysis.IsFinite(row[k]) {
			return bad
		}
	}
	for _, k := range []string{"sample_count", "excluded"} {
		if !analysis.IsNonNegInt(row[k]) {
			return bad
		}
	}
	for _, k := range []string{"numerator", "denominator", "sampled_span_ns"} {
		if row[k] != nil && !analysis.IsNonNegInt(row[k]) {
			return bad
		}
	}
	if cov := row["coverage_ratio"]; cov != nil {
		f, okF := strictFiniteFloat(cov)
		if !okF || f < 0 || f > 1 {
			return bad
		}
	}
	for _, k := range publicTextKeys {
		if err := validatePublicLabel(row[k], vocab); err != nil {
			return bad
		}
		if k != "missing_reason" && row[k] == nil {
			return bad
		}
	}
	status, _ := asMap(row["status"])["value"].(string)
	if status != "observed" && status != "derived" && status != "missing" && status != "not_applicable" {
		return bad
	}
	missing := status == "missing" || status == "not_applicable"
	if missing != (row["value"] == nil) || missing != (row["missing_reason"] != nil) {
		return bad
	}
	sce, okSCE := row["source_comparison_eligible"].(bool)
	pca, okPCA := row["public_comparison_authorized"].(bool)
	if !okSCE || !okPCA || pca || (missing && sce) {
		return bad
	}
	if row["request_identity_sha256"] != nil && !analysis.IsHex(row["request_identity_sha256"], 64) {
		return bad
	}
	group, okGrp := row["group"].(map[string]any)
	if !okGrp || !hasExactMapKeys(group, []string{"workload_identity_sha256", "category", "error_category"}) {
		return bad
	}
	if group["workload_identity_sha256"] != nil && !analysis.IsHex(group["workload_identity_sha256"], 64) {
		return bad
	}
	if err := validatePublicLabel(group["category"], vocab); err != nil {
		return bad
	}
	if err := validatePublicLabel(group["error_category"], vocab); err != nil {
		return bad
	}
	lims, okLims := row["limitations"].([]any)
	if !okLims {
		return bad
	}
	for _, lim := range lims {
		if lim == nil || validatePublicLabel(lim, vocab) != nil {
			return bad
		}
	}
	return nil
}

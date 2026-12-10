package reporting

import (
	"encoding/json"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"

	"inferyard/internal/evidence"
)

func efRequire(cond bool, reason string) error {
	if !cond {
		return evidence.NewEvidenceError("engine_fit_" + reason)
	}
	return nil
}

func efRequireFields(v any, names []string, reason string) (map[string]any, error) {
	m, ok := v.(map[string]any)
	if !ok || m == nil || len(m) != len(names) {
		return nil, evidence.NewEvidenceError("engine_fit_" + reason)
	}
	for _, n := range names {
		if _, exists := m[n]; !exists {
			return nil, evidence.NewEvidenceError("engine_fit_" + reason)
		}
	}
	return m, nil
}

func efText(v any) bool {
	s, ok := v.(string)
	return ok && strings.TrimSpace(s) != ""
}

func efIsHex64(v any) bool {
	s, ok := v.(string)
	if !ok || len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func efStrictBigInt(v any) (*big.Int, bool) {
	switch n := v.(type) {
	case int:
		return big.NewInt(int64(n)), true
	case int64:
		return big.NewInt(n), true
	case int32:
		return big.NewInt(int64(n)), true
	case uint64:
		return new(big.Int).SetUint64(n), true
	case *big.Int:
		if n == nil {
			return nil, false
		}
		return new(big.Int).Set(n), true
	case json.Number:
		s := string(n)
		if strings.ContainsAny(s, ".eE") {
			return nil, false
		}
		bi, ok := new(big.Int).SetString(s, 10)
		return bi, ok
	default:
		return nil, false
	}
}

func efStrictFiniteFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func efIsStrictIntType(v any) bool {
	switch n := v.(type) {
	case int, int64, int32, uint64, *big.Int:
		return true
	case json.Number:
		return !strings.ContainsAny(string(n), ".eE")
	default:
		return false
	}
}

// efNumber mirrors engine_fit_validation.py:number(value, integer=...).
func efNumber(v any, integerOnly bool) bool {
	if integerOnly || efIsStrictIntType(v) {
		n, ok := strictInt(v)
		return ok && n >= 0
	}
	f, ok := efStrictFiniteFloat(v)
	return ok && f >= 0
}

func efAbsNumber(v any) bool {
	if efIsStrictIntType(v) {
		bi, ok := efStrictBigInt(v)
		if !ok {
			return false
		}
		return new(big.Int).Abs(bi).Cmp(big.NewInt(math.MaxInt64)) <= 0
	}
	f, ok := efStrictFiniteFloat(v)
	return ok && !math.IsNaN(math.Abs(f)) && !math.IsInf(math.Abs(f), 0)
}

func efRequestCounts(rows []map[string]any) map[string]any {
	counts := map[string]any{"planned": len(rows)}
	for _, s := range efStatuses {
		counts[s] = 0
	}
	for _, row := range rows {
		if st, ok := row["status"].(string); ok {
			if cur, exists := counts[st].(int); exists {
				counts[st] = cur + 1
			}
		}
	}
	return counts
}

func efRequestRows(plan map[string]any) []map[string]any {
	cases, _ := sliceOfAnyMaps(plan["cases"])
	params := asMap(plan["parameters"])
	reps, _ := strictInt(params["repetitions"])
	rows := make([]map[string]any, 0, len(cases)*int(reps))
	idx := 0
	for r := int64(0); r < reps; r++ {
		for _, c := range cases {
			idx++
			rows = append(rows, map[string]any{
				"request_id": efFormatReqID(idx),
				"case_id":    c["id"],
				"status":     "not_executed",
				"reason":     "not_started",
				"response":   nil,
			})
		}
	}
	return rows
}

func efFormatReqID(index int) string {
	digits := [7]byte{'r', '0', '0', '0', '0', '0', '0'}
	n := index
	for i := 6; i >= 1 && n > 0; i-- {
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[:])
}

func efObservation(values []any, op func([]any) any, missingReason string, requireAll bool) map[string]any {
	present := make([]any, 0, len(values))
	for _, v := range values {
		if v != nil {
			present = append(present, v)
		}
	}
	missing := len(present) == 0 || (requireAll && len(present) != len(values))
	var val, reason any
	if missing {
		reason = missingReason
	} else {
		val = op(present)
	}
	return map[string]any{
		"value":          val,
		"reason":         reason,
		"sample_count":   len(present),
		"expected_count": len(values),
	}
}

func efMedianOp(values []any) any {
	ordered := append([]any(nil), values...)
	sort.SliceStable(ordered, func(i, j int) bool {
		fi, _ := efStrictFiniteFloat(ordered[i])
		fj, _ := efStrictFiniteFloat(ordered[j])
		return fi < fj
	})
	mid := len(ordered) / 2
	if len(ordered)%2 == 1 {
		return ordered[mid]
	}
	a, _ := efStrictFiniteFloat(ordered[mid-1])
	b, _ := efStrictFiniteFloat(ordered[mid])
	return a/2 + b/2
}

func efSumIntsOp(values []any) any {
	total := new(big.Int)
	for _, v := range values {
		if bi, ok := efStrictBigInt(v); ok {
			total.Add(total, bi)
		}
	}
	return total
}

func efMaxIntOp(values []any) any {
	best, _ := efStrictBigInt(values[0])
	for _, v := range values[1:] {
		if bi, ok := efStrictBigInt(v); ok && bi.Cmp(best) > 0 {
			best = bi
		}
	}
	return best
}

func efMinIntOp(values []any) any {
	best, _ := efStrictBigInt(values[0])
	for _, v := range values[1:] {
		if bi, ok := efStrictBigInt(v); ok && bi.Cmp(best) < 0 {
			best = bi
		}
	}
	return best
}

func efObservations(run map[string]any, rows []map[string]any) map[string]any {
	completed := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if row["status"] == "completed" {
			completed = append(completed, asMap(row["response"]))
		}
	}
	resources, _ := sliceOfAnyMaps(run["resources"])
	elapsed := make([]any, len(completed))
	firstContent := make([]any, len(completed))
	compTokens := make([]any, len(completed))
	for i, r := range completed {
		elapsed[i] = r["elapsed_ms"]
		firstContent[i] = r["first_content_ms"]
		compTokens[i] = r["completion_tokens"]
	}
	rss := make([]any, len(resources))
	avail := make([]any, len(resources))
	for i, r := range resources {
		rss[i] = r["process_tree_rss_bytes"]
		avail[i] = r["memory_available_bytes"]
	}
	tokenReason := "no_completed_requests"
	if len(completed) > 0 {
		tokenReason = "incomplete_endpoint_usage"
	}
	return map[string]any{
		"client_elapsed_median_ms":            efObservation(elapsed, efMedianOp, "no_completed_requests", false),
		"client_first_content_median_ms":      efObservation(firstContent, efMedianOp, "no_observed_content", false),
		"endpoint_completion_tokens_total":    efObservation(compTokens, efSumIntsOp, tokenReason, true),
		"boundary_process_tree_rss_max_bytes": efObservation(rss, efMaxIntOp, "no_observed_process_tree_rss", false),
		"boundary_memory_available_min_bytes": efObservation(avail, efMinIntOp, "no_observed_available_memory", false),
	}
}

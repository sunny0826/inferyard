package reporting

import (
	"inferyard/internal/analysis"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
)

var (
	overheadFirstEventFields = [][2]string{{"L01", "t_first_content_ns"}, {"L02", "t_first_answer_ns"}}
	overheadEngineRateCodes  = []string{"L06", "L07"}
)

func firstEventProjection(row map[string]any) map[string]any {
	start, okS := strictNonNegInt(row["t_send_ns"])
	end, okE := strictNonNegInt(row["t_terminal_ns"])
	validSpan := okS && okE && start <= end
	out := make(map[string]any, len(overheadFirstEventFields))
	for _, spec := range overheadFirstEventFields {
		ev, okEv := strictInt(row[spec[1]])
		if validSpan && okEv && start < ev && ev <= end {
			out[spec[0]] = ev - start
		} else {
			out[spec[0]] = nil
		}
	}
	return out
}

func engineRateProjection(row map[string]any) map[string]any {
	rates := timing.EngineRates(row)
	out := make(map[string]any, len(rates))
	for code, raw := range rates {
		m := asMap(raw)
		out[code] = map[string]any{
			"value":            m["value"],
			"source":           m["source"],
			"processed_tokens": m["processed_tokens"],
			"cache_tokens":     m["cache_tokens"],
			"reason":           m["reason"],
		}
	}
	return out
}

func blockGapProjection(row map[string]any) map[string]any {
	capture := row["arrival_capture"]
	blocks, blocksOK := []map[string]any{}, true
	if rawBlocks, exists := row["block_arrivals"]; exists {
		blocks, blocksOK = strictMapSlice(rawBlocks)
	}
	start, okS := strictNonNegInt(row["t_send_ns"])
	end, okE := strictNonNegInt(row["t_terminal_ns"])
	wantCapture := map[string]any{"streaming": true, "source": "decoded_delta"}
	valid := row["execution_state"] == "completed" &&
		evidence.ValuesEqual(capture, wantCapture) &&
		okS && okE && start <= end && blocksOK && len(blocks) >= 2
	last := start
	if valid {
		for idx, block := range blocks {
			bIdx, okIdx := strictInt(block["index"])
			ch, _ := block["channel"].(string)
			stamp, okSt := strictInt(block["monotonic_ns"])
			if !okIdx || bIdx != int64(idx+1) || (ch != "content" && ch != "reasoning") || !okSt || stamp < last || stamp > end {
				valid = false
				break
			}
			last = stamp
		}
	}
	var gaps []float64
	var shape any
	if valid {
		gaps = make([]float64, len(blocks)-1)
		channels := make([]string, len(blocks))
		for i, b := range blocks {
			channels[i] = asString(b["channel"])
			if i > 0 {
				aNS, _ := strictInt(blocks[i-1]["monotonic_ns"])
				bNS, _ := strictInt(blocks[i]["monotonic_ns"])
				gaps[i-1] = float64(bNS-aNS) / 1e6
			}
		}
		if dig, err := canonicalDigest(map[string]any{"capture": capture, "channels": channels}); err == nil {
			shape = dig
		}
	}
	dist := analysis.Distribution(gaps)
	stats := make(map[string]any, len(overheadBlockStats))
	for _, s := range overheadBlockStats {
		stats["within_request_"+s] = dist[s]
	}
	return map[string]any{
		"shape":      shape,
		"gap_count":  len(gaps),
		"statistics": stats,
	}
}

func assessFirstEvent(protocol map[string]any, trials []map[string]any) map[string]any {
	frozen := asMap(protocol["first_event_contract"])
	caseIDs, _ := toStringSlice(protocol["case_ids"])
	tolFloat, _ := strictFiniteFloat(frozen["tolerance_ratio"])
	results := make(map[string]any, len(overheadFirstEventFields))
	for _, spec := range overheadFirstEventFields {
		code := spec[0]
		arms := make([][]int64, len(trials))
		valid := len(trials) == 4
		for ti, t := range trials {
			reqs := asMapSlice(t["requests"])
			if len(reqs) != len(caseIDs) {
				valid = false
				continue
			}
			vals := make([]int64, len(reqs))
			for ri, r := range reqs {
				v, ok := strictPosInt(asMap(r["first_event_ns"])[code])
				if !ok {
					valid = false
				}
				vals[ri] = v
			}
			arms[ti] = vals
		}
		pairs := []map[string]any{}
		var worstOut any
		passed := false
		if valid {
			var worst float64
			pairs, worst = abbaPairMetrics(arms, func(a, b int64) float64 {
				return float64(b-a) / float64(a)
			}, "case_relative_latency_changes", "median_relative_latency_change")
			worstOut = worst
			passed = worst <= tolFloat
		}
		reasons := []string{}
		if !passed {
			if !valid {
				reasons = []string{"first_event_missing_invalid_or_zero"}
			} else {
				reasons = []string{"first_event_perturbation_exceeds_frozen_tolerance"}
			}
		}
		results[code] = map[string]any{
			"definition":                      frozen["definition"],
			"passed":                          passed,
			"tolerance_ratio":                 frozen["tolerance_ratio"],
			"pairs":                           pairs,
			"max_absolute_pair_median_change": worstOut,
			"reasons":                         reasons,
		}
	}
	return results
}

type engineRateWork struct {
	processed int64
	cache     int64
}

func extractEngineRateWork(rate map[string]any) (engineRateWork, float64, bool) {
	if rate == nil || rate["source"] != timing.Definition || rate["reason"] != nil {
		return engineRateWork{}, 0, false
	}
	val, okV := strictFiniteFloat(rate["value"])
	proc, okP := strictPosInt(rate["processed_tokens"])
	cache, okC := strictNonNegInt(rate["cache_tokens"])
	if !okV || val <= 0 || !okP || !okC {
		return engineRateWork{}, 0, false
	}
	return engineRateWork{processed: proc, cache: cache}, val, true
}

func assessEngineRates(protocol map[string]any, trials []map[string]any) map[string]any {
	frozen := asMap(protocol["engine_rate_contract"])
	caseIDs, _ := toStringSlice(protocol["case_ids"])
	tolFloat, _ := strictFiniteFloat(frozen["tolerance_ratio"])
	results := make(map[string]any, len(overheadEngineRateCodes))
	for _, code := range overheadEngineRateCodes {
		armsVals := make([][]float64, len(trials))
		armsWork := make([][]engineRateWork, len(trials))
		valid := len(trials) == 4
		for ti, t := range trials {
			reqs := asMapSlice(t["requests"])
			if len(reqs) != len(caseIDs) {
				valid = false
				continue
			}
			vals := make([]float64, len(reqs))
			works := make([]engineRateWork, len(reqs))
			for ri, r := range reqs {
				rate := asMap(asMap(r["engine_rates"])[code])
				w, v, ok := extractEngineRateWork(rate)
				if !ok {
					valid = false
				}
				vals[ri], works[ri] = v, w
			}
			armsVals[ti], armsWork[ti] = vals, works
		}
		matched := valid
		if matched {
			for i := range caseIDs {
				ref := armsWork[0][i]
				for a := 1; a < 4; a++ {
					if armsWork[a][i] != ref {
						matched = false
						break
					}
				}
				if !matched {
					break
				}
			}
		}
		pairs := []map[string]any{}
		var worstOut any
		passed := false
		if matched {
			var worst float64
			pairs, worst = abbaPairMetrics(armsVals, func(a, b float64) float64 {
				return (b - a) / a
			}, "case_relative_rate_changes", "median_relative_rate_change")
			worstOut = worst
			passed = worst <= tolFloat
		}
		reasons := []string{}
		if !passed {
			switch {
			case !valid:
				reasons = []string{"engine_rate_missing_or_invalid"}
			case !matched:
				reasons = []string{"engine_processed_or_cache_work_differs"}
			default:
				reasons = []string{"engine_rate_perturbation_exceeds_frozen_tolerance"}
			}
		}
		results[code] = map[string]any{
			"definition":                      overheadEngineRateDef,
			"timing_definition":               timing.Definition,
			"passed":                          passed,
			"tolerance_ratio":                 frozen["tolerance_ratio"],
			"pairs":                           pairs,
			"max_absolute_pair_median_change": worstOut,
			"reasons":                         reasons,
		}
	}
	return results
}

type blockGapKey struct {
	shape string
	count int64
}

func blockGapKnown(row map[string]any, statistic string) (blockGapKey, float64, bool) {
	if row == nil {
		return blockGapKey{}, 0, false
	}
	val, okV := strictFiniteFloat(asMap(row["statistics"])[statistic])
	cnt, okC := strictInt(row["gap_count"])
	shape, okSh := row["shape"].(string)
	minCnt := int64(1)
	if statistic == "within_request_p95" {
		minCnt = 20
	}
	if !okV || val < 0 || !okC || cnt < minCnt || !okSh || len(shape) != 64 {
		return blockGapKey{}, 0, false
	}
	return blockGapKey{shape: shape, count: cnt}, val, true
}

func assessBlockGaps(protocol map[string]any, trials []map[string]any) map[string]any {
	frozen := asMap(protocol["block_gap_contract"])
	caseIDs, _ := toStringSlice(protocol["case_ids"])
	statsList, _ := toStringSlice(frozen["statistics"])
	tolMS, _ := strictFiniteFloat(frozen["tolerance_ms"])
	results := make(map[string]any, len(statsList))
	for _, stat := range statsList {
		armsVals := make([][]float64, len(trials))
		armsKeys := make([][]blockGapKey, len(trials))
		valid := len(trials) == 4
		for ti, t := range trials {
			reqs := asMapSlice(t["requests"])
			if len(reqs) != len(caseIDs) {
				valid = false
				continue
			}
			vals := make([]float64, len(reqs))
			keys := make([]blockGapKey, len(reqs))
			for ri, r := range reqs {
				k, v, ok := blockGapKnown(asMap(r["block_gaps"]), stat)
				if !ok {
					valid = false
				}
				vals[ri], keys[ri] = v, k
			}
			armsVals[ti], armsKeys[ti] = vals, keys
		}
		matched := valid
		if matched {
			for i := range caseIDs {
				ref := armsKeys[0][i]
				for a := 1; a < 4; a++ {
					if armsKeys[a][i] != ref {
						matched = false
						break
					}
				}
				if !matched {
					break
				}
			}
		}
		pairs := []map[string]any{}
		var worstOut any
		passed := false
		if matched {
			var worst float64
			pairs, worst = abbaPairMetrics(armsVals, func(a, b float64) float64 {
				return b - a
			}, "case_gap_changes_ms", "median_gap_change_ms")
			worstOut = worst
			passed = worst <= tolMS
		}
		reasons := []string{}
		if !passed {
			switch {
			case !valid:
				reasons = []string{"block_statistic_missing_or_invalid"}
			case !matched:
				reasons = []string{"block_shape_differs"}
			default:
				reasons = []string{"block_gap_perturbation_exceeds_frozen_tolerance"}
			}
		}
		results[stat] = map[string]any{
			"definition":                         overheadBlockGapDef,
			"passed":                             passed,
			"tolerance_ms":                       frozen["tolerance_ms"],
			"pairs":                              pairs,
			"max_absolute_pair_median_change_ms": worstOut,
			"reasons":                            reasons,
		}
	}
	return results
}

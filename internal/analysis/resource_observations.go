package analysis

import (
	"slices"
	"strings"
)

// AddSensorObservations appends C07 temperature and C08 frequency observations to output.
func AddSensorObservations(output *Observations, requests, samples []map[string]any) {
	active := make([]map[string]any, 0, len(requests))
	for _, r := range requests {
		if isTruthy(r["request_id"]) {
			active = append(active, r)
		}
	}
	if len(active) == 0 {
		return
	}
	type srcSem struct {
		source    string
		semantics string
	}
	grouped := map[string]map[srcSem]map[string][]map[string]any{
		"temperature": {},
		"frequency":   {},
	}
	for _, s := range samples {
		mn := asString(s["metric_name"])
		bySrc, ok := grouped[mn]
		if !ok {
			continue
		}
		key := srcSem{source: asString(s["source"]), semantics: asString(s["semantics"])}
		byReq, ok := bySrc[key]
		if !ok {
			byReq = map[string][]map[string]any{}
			bySrc[key] = byReq
		}
		reqID := asString(s["request_id"])
		byReq[reqID] = append(byReq[reqID], s)
	}
	sortedSources := map[string][]srcSem{}
	for m, bySrc := range grouped {
		list := make([]srcSem, 0, len(bySrc))
		for k := range bySrc {
			list = append(list, k)
		}
		slices.SortFunc(list, func(a, b srcSem) int {
			if a.source != b.source {
				return strings.Compare(a.source, b.source)
			}
			return strings.Compare(a.semantics, b.semantics)
		})
		sortedSources[m] = list
	}

	emptyEndpoint := map[string]any{}
	for _, row := range active {
		state := asString(row["execution_state"])
		valid := state == "completed" || state == "failed"
		reqID := asString(row["request_id"])
		cat := asString(row["category"])
		for _, spec := range [][3]string{
			{"temperature", "C07", "celsius"},
			{"frequency", "C08", "Hz"},
		} {
			metric, code, unit := spec[0], spec[1], spec[2]
			sources := sortedSources[metric]
			if len(sources) == 0 {
				output.Add(code, "observed_max", nil, ObservationOpts{
					RequestID: reqID,
					Category:  cat,
					Reason:    "sensor_evidence_unavailable",
					Unit:      unit,
				})
				continue
			}
			for _, ss := range sources {
				selected, excluded, reasons := SelectSamples(row, grouped[metric][ss][reqID], metric, emptyEndpoint)
				usable := len(selected) > 0 && valid && !slices.Contains(reasons, "source_changed")
				var iv *[2]int64
				var cov *float64
				if usable {
					span, c := spanCoverage(row, selected)
					iv = &span
					cov = c
				}
				reason := "no_sensor_samples_in_window"
				if !valid {
					reason = "request_not_validly_executed"
				} else if slices.Contains(reasons, "source_changed") {
					reason = "source_changed"
				} else if len(reasons) > 0 {
					reason = reasons[0]
				}
				ops := []struct {
					stat    string
					wantMax bool
				}{{"observed_max", true}}
				if metric == "frequency" {
					ops = append(ops, struct {
						stat    string
						wantMax bool
					}{"observed_min", false})
				}
				vals := make([]any, len(selected))
				for i, s := range selected {
					vals[i] = s["value"]
				}
				lims := make([]string, 0, 4+len(reasons))
				lims = append(lims, ss.semantics, "no_throttling_inference",
					"sampled_extremum_not_instantaneous_peak",
					"coverage_is_sample_span_not_continuous_observation")
				lims = append(lims, reasons...)
				for _, op := range ops {
					var val any
					if usable {
						val = extremumScalar(vals, op.wantMax)
					}
					output.Add(code, op.stat, val, ObservationOpts{
						RequestID: reqID,
						Category:  cat,
						Source:    ss.source,
						Unit:      unit,
						Count:     len(selected),
						Excluded:  excluded,
						Reason:    reason,
						Interval:  iv,
						Coverage:  cov,
						Limits:    lims,
					})
				}
			}
		}
	}
}

// BuildResourceObservations reduces C01-C08 resources and returns both the summary and observations.
func BuildResourceObservations(
	run map[string]any,
	workloadID string,
	requests, samples []map[string]any,
	config map[string]any,
	evidence []map[string]any,
	complete bool,
) (map[string]any, []map[string]any, error) {
	reduced := ReduceResources(requests, samples, config)
	output, err := NewObservations(run, workloadID, evidence, complete)
	if err != nil {
		return nil, nil, err
	}
	for _, row := range reduced["requests"].([]map[string]any) {
		metrics := asMap(row["metrics"])
		cat := asString(row["category"])
		reqID := asString(row["request_id"])

		addMetric := func(code, stat string, m map[string]any, useVal bool, customVal any, customReason, unit string) {
			val := m["value"]
			if useVal {
				val = customVal
			}
			reason := customReason
			if reason == "" {
				reason = asString(m["reason"])
			}
			sc, _ := strictInt(m["sample_count"])
			excl, _ := strictInt(m["excluded"])
			var iv *[2]int64
			if rawIV, ok := m["interval"].([]any); ok && len(rawIV) == 2 {
				l, _ := strictInt(rawIV[0])
				r, _ := strictInt(rawIV[1])
				pair := [2]int64{l, r}
				iv = &pair
			}
			var cov *float64
			if m["coverage"] != nil {
				if c, ok := strictFiniteFloat(m["coverage"]); ok {
					cov = &c
				}
			}
			lims, _ := m["limitations"].([]string)
			output.Add(code, stat, val, ObservationOpts{
				Category:  cat,
				RequestID: reqID,
				Count:     int(sc),
				Excluded:  int(excl),
				Reason:    reason,
				Limits:    lims,
				Interval:  iv,
				Coverage:  cov,
				Unit:      unit,
			})
		}

		for _, pair := range [][2]string{
			{"C01", "observed_min"},
			{"C02", "observed_peak"},
			{"C03", "peak_minus_idle_baseline"},
			{"C04", "observed_cpu_seconds"},
			{"C05", "observed_single_core_percent"},
		} {
			addMetric(pair[0], pair[1], asMap(metrics[pair[0]]), false, nil, "", "")
		}
		cpu := asMap(metrics["C04"])
		covVal, hasCov := strictFiniteFloat(cpu["coverage"])
		covIsOne := hasCov && covVal == 1.0
		var fullCPUVal any
		if covIsOne {
			fullCPUVal = cpu["value"]
		}
		fullCPUReason := asString(cpu["reason"])
		if fullCPUReason == "" && !covIsOne {
			fullCPUReason = "request_boundaries_not_covered"
		}
		addMetric("C04", "full_request_cpu_seconds", cpu, true, fullCPUVal, fullCPUReason, "")

		c06 := asMap(metrics["C06"])
		for _, name := range []string{"system_swap_in", "system_swap_out"} {
			m := asMap(c06[name])
			addMetric("C06", name+"_pages", m, false, nil, "", "")
			var bytesVal any
			if m["value"] != nil {
				bytesVal = mulScalar(m["value"], m["scale"])
			}
			addMetric("C06", name+"_bytes", m, true, bytesVal, "", "bytes")
		}
	}
	AddSensorObservations(output, requests, samples)
	return reduced, output.Items, nil
}

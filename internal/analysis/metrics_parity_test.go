package analysis

import (
	"fmt"
	"math"
	"testing"

	"inferyard/internal/contracts/timing"
)

func TestPerformanceAndDistributionContracts(t *testing.T) {
	distInputs := []struct {
		name         string
		n            int
		excluded     int
		wantP95      bool
		wantExplorat bool
	}{
		{"empty", 0, 2, false, false},
		{"one", 1, 0, false, false},
		{"nineteen", 19, 1, false, false},
		{"twenty_exploratory", 20, 0, true, true},
		{"twentyfive", 25, 3, true, true},
		{"hundred_full", 100, 0, true, false},
	}
	for _, di := range distInputs {
		vals := make([]float64, di.n)
		for i := 0; i < di.n; i++ {
			vals[i] = float64((di.n-i)*3)/2.0 + 0.25
		}
		d := Distribution(vals, di.excluded)
		assertCanonicalValid(t, "dist/"+di.name, d)
		if sc, _ := strictInt(d["sample_count"]); sc != int64(di.n) {
			t.Fatalf("%s: sample_count=%v, want %d", di.name, d["sample_count"], di.n)
		}
		if ex, _ := strictInt(d["excluded"]); ex != int64(di.excluded) {
			t.Fatalf("%s: excluded=%v, want %d", di.name, d["excluded"], di.excluded)
		}
		if di.n == 0 {
			if d["p50"] != nil || d["min"] != nil || d["max"] != nil {
				t.Fatalf("empty dist should have nil stats: %#v", d)
			}
		} else {
			if d["p50"] == nil || d["min"] == nil || d["max"] == nil {
				t.Fatalf("%s: expected non-nil p50/min/max: %#v", di.name, d)
			}
		}
		if (d["p95"] != nil) != di.wantP95 {
			t.Fatalf("%s: p95=%v, wantNonNil=%v", di.name, d["p95"], di.wantP95)
		}
		if asBool(d["p95_exploratory"]) != di.wantExplorat {
			t.Fatalf("%s: p95_exploratory=%v, want %v", di.name, d["p95_exploratory"], di.wantExplorat)
		}
	}

	manyArrivals := make([]any, 22)
	for i := range manyArrivals {
		manyArrivals[i] = map[string]any{"monotonic_ns": int64(100_000_000 + i*15_000_000)}
	}
	rawTiming := map[string]any{"cache_n": 12, "prompt_n": 64, "prompt_ms": 320.0, "predicted_n": 21, "predicted_ms": 500.0}
	requests := []map[string]any{
		{
			"request_id": "req-0", "case_id": "qa-0", "category": "qa",
			"execution_state": "completed", "engine_build_verified": true,
			"t_send_ns": 100_000_000, "t_first_content_ns": 180_000_000,
			"t_first_answer_ns": 220_000_000, "t_terminal_ns": 1_100_000_000,
			"completion_tokens": 40, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"arrival_capture": map[string]any{"streaming": true}, "block_arrivals": manyArrivals,
			"engine_timings": []any{timing.CaptureTimings(rawTiming, true)},
		},
		{
			"request_id": "req-1", "case_id": "qa-1", "category": "qa",
			"execution_state": "completed", "engine_build_verified": false,
			"t_send_ns": 200_000_000, "t_first_content_ns": 250_000_000,
			"t_first_answer_ns": nil, "t_terminal_ns": 700_000_000,
			"completion_tokens": 10, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"arrival_capture": map[string]any{"streaming": false}, "block_arrivals": []any{},
			"engine_timings": []any{timing.CaptureTimings(rawTiming, true, timing.ServerDefinition)},
		},
		{
			"request_id": "req-2", "case_id": "qa-2", "category": "qa",
			"execution_state": "failed", "error_category": "total_timeout",
			"t_send_ns": 300_000_000, "t_first_content_ns": 450_000_000,
			"t_first_answer_ns": 500_000_000, "t_terminal_ns": 1_300_000_000,
			"completion_tokens": nil, "token_source": nil, "token_scope": nil,
			"arrival_capture": nil, "block_arrivals": []any{},
		},
		{
			"request_id": "req-3", "case_id": "qa-3", "category": "qa",
			"execution_state": "failed", "error_category": nil,
			"t_send_ns": 500_000_000, "t_first_content_ns": 400_000_000,
			"t_first_answer_ns": nil, "t_terminal_ns": 500_000_000,
			"completion_tokens": 0, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
		},
		{
			"request_id": "req-4", "case_id": "math-0", "category": "math",
			"execution_state": "completed", "engine_build_verified": false,
			"t_send_ns": 0, "t_first_content_ns": 100_000_000,
			"t_first_answer_ns": 100_000_000, "t_terminal_ns": 500_000_000,
			"completion_tokens": 15, "token_source": "client", "token_scope": "completion_tokens",
			"arrival_capture": map[string]any{"streaming": true},
			"block_arrivals":  []any{map[string]any{"monotonic_ns": 100_000_000}},
			"engine_timings":  []any{timing.CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 20, "prompt_ms": 50.0, "predicted_n": 15, "predicted_ms": 250.0, "predicted_per_second": 60.0}, true, timing.StrataDefinition)},
		},
		{
			"request_id": nil, "case_id": "math-1", "category": "math",
			"execution_state": "not_executed",
		},
	}

	parsed, _ := roundtripStrict(t, map[string]any{"requests": requests})
	reqSlice := asMapSlice(parsed.(map[string]any)["requests"])

	t0 := RequestTiming(reqSlice[0])
	assertCanonicalValid(t, "req-0 timing", t0)
	if v, ok := strictFiniteFloat(asMap(t0["L01"])["value"]); !ok || math.Abs(v-80.0) > 1e-6 {
		t.Fatalf("req-0 L01 = %#v, want 80.0", t0["L01"])
	}
	if v, ok := strictFiniteFloat(asMap(t0["L03"])["value"]); !ok || math.Abs(v-1000.0) > 1e-6 {
		t.Fatalf("req-0 L03 = %#v, want 1000.0", t0["L03"])
	}
	if v, ok := strictFiniteFloat(asMap(t0["L07"])["value"]); !ok || math.Abs(v-40.0) > 1e-6 {
		t.Fatalf("req-0 L07 = %#v, want 40.0", t0["L07"])
	}
	// Non-streaming req-1 has L01=50ms, nil L02, and non-streaming L05 reason.
	t1 := RequestTiming(reqSlice[1])
	if v, ok := strictFiniteFloat(asMap(t1["L01"])["value"]); !ok || math.Abs(v-50.0) > 1e-6 {
		t.Fatalf("non-streaming req-1 L01 = %#v, want 50.0", t1["L01"])
	}
	if asMap(t1["L02"])["value"] != nil || asMap(t1["L05"])["reason"] == nil {
		t.Fatalf("non-streaming req-1 expected nil L02 and non-nil L05 reason: L02=%#v L05=%#v", t1["L02"], t1["L05"])
	}
	// Failed req-3 has negative first-content delta -> nil L01.
	t3 := RequestTiming(reqSlice[3])
	if asMap(t3["L01"])["value"] != nil {
		t.Fatalf("clock-inverted req-3 L01 should be nil, got %#v", t3["L01"])
	}
	// Strata timing req-4 surfaces engine decode rate.
	t4 := RequestTiming(reqSlice[4])
	if v, ok := strictFiniteFloat(asMap(t4["L07"])["value"]); !ok || math.Abs(v-60.0) > 1e-6 {
		t.Fatalf("req-4 strata L07 = %#v, want 60.0", t4["L07"])
	}
	// Not executed req-5 has nil L03.
	t5 := RequestTiming(reqSlice[5])
	if asMap(t5["L03"])["value"] != nil {
		t.Fatalf("not_executed req-5 L03 should be nil, got %#v", t5["L03"])
	}

	summary := SummarizePerformance(reqSlice)
	assertCanonicalValid(t, "SummarizePerformance", summary)
	if qa := asMap(summary["qa"]); qa == nil || asInt64(qa["completed"]) != 2 || asInt64(qa["failed"]) != 2 {
		t.Fatalf("unexpected SummarizePerformance qa: %#v", summary["qa"])
	}
	if m := asMap(summary["math"]); m == nil || asInt64(m["completed"]) != 1 || asInt64(m["planned"]) != 2 {
		t.Fatalf("unexpected SummarizePerformance math: %#v", summary["math"])
	}
}

func TestThroughputContracts(t *testing.T) {
	mkRow := func(i int, extra map[string]any) map[string]any {
		r := map[string]any{
			"case_id": fmt.Sprintf("c-%d", i), "category": "qa",
			"request_id": fmt.Sprintf("r-%d", i), "execution_state": "completed",
			"quality_state": "pass", "t_send_ns": int64(i) * 1_000_000_000,
			"t_terminal_ns": int64(i)*1_000_000_000 + 400_000_000,
			"completion_tokens": 20, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
		}
		for k, v := range extra {
			r[k] = v
		}
		return r
	}
	scenarios := []struct {
		name              string
		complete          bool
		thresholds        map[string]any
		requests          []any
		wantGoodputValue  bool
		wantTokenRateVal  bool
	}{
		{
			name: "valid_goodput", complete: true,
			thresholds: map[string]any{"quality_state": "pass", "e2e_latency_ms_max": 500},
			requests: []any{
				mkRow(0, nil),
				mkRow(1, map[string]any{"t_terminal_ns": int64(1_800_000_000)}),
				mkRow(2, map[string]any{"quality_state": "fail"}),
				mkRow(3, map[string]any{"execution_state": "failed"}),
			},
			wantGoodputValue: true, wantTokenRateVal: true,
		},
		{
			name: "partial_tokens_and_indet", complete: false,
			thresholds: map[string]any{"quality_state": "pass", "e2e_latency_ms_max": 500},
			requests: []any{
				mkRow(0, map[string]any{"completion_tokens": nil}),
				mkRow(1, map[string]any{"quality_state": "unscorable"}),
				mkRow(2, map[string]any{"t_terminal_ns": int64(1_500_000_000)}),
			},
			wantGoodputValue: false, wantTokenRateVal: false,
		},
		{
			name: "not_applicable_and_no_thresholds", complete: true, thresholds: nil,
			requests:         []any{mkRow(0, map[string]any{"quality_state": "not_applicable"})},
			wantGoodputValue: false, wantTokenRateVal: true,
		},
		{
			name: "no_thresholds", complete: true, thresholds: nil,
			requests: []any{mkRow(0, nil)}, wantGoodputValue: false, wantTokenRateVal: true,
		},
		{
			name: "empty", complete: false, thresholds: nil,
			requests: []any{}, wantGoodputValue: false, wantTokenRateVal: false,
		},
		{
			name: "bad_window", complete: false, thresholds: nil,
			requests:         []any{mkRow(0, map[string]any{"t_terminal_ns": int64(0)})},
			wantGoodputValue: false, wantTokenRateVal: false,
		},
	}

	run := sampleRun("phase2.v1")
	ev := sampleEvidence()
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			parsed, _ := roundtripStrict(t, map[string]any{"requests": sc.requests, "thresholds": sc.thresholds})
			pm := parsed.(map[string]any)
			var th map[string]any
			if pm["thresholds"] != nil {
				th = asMap(pm["thresholds"])
			}
			items, err := ThroughputObservations(ThroughputInput{
				Run: run, WorkloadID: "wl-1", Evidence: ev, Complete: sc.complete, Thresholds: th,
			}, asMapSlice(pm["requests"]))
			if err != nil {
				t.Fatalf("ThroughputObservations(%s): %v", sc.name, err)
			}
			assertCanonicalValid(t, "throughput/"+sc.name, items)
			byMetric := map[string]map[string]any{}
			for _, it := range items {
				byMetric[asString(it["metric_id"])] = it
			}
			for _, mid := range []string{"N01", "N02", "N04"} {
				if _, ok := byMetric[mid]; !ok {
					t.Fatalf("%s: missing throughput observation %s", sc.name, mid)
				}
			}
			if (byMetric["N02"]["value"] != nil) != sc.wantGoodputValue {
				t.Fatalf("%s: N02(goodput) value=%v missing_reason=%v, wantVal=%v", sc.name, byMetric["N02"]["value"], byMetric["N02"]["missing_reason"], sc.wantGoodputValue)
			}
			if (byMetric["N04"]["value"] != nil) != sc.wantTokenRateVal {
				t.Fatalf("%s: N04(output_tps) value=%v missing_reason=%v, wantVal=%v", sc.name, byMetric["N04"]["value"], byMetric["N04"]["missing_reason"], sc.wantTokenRateVal)
			}
		})
	}
}

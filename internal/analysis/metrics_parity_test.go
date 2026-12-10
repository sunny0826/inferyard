package analysis

import (
	"fmt"
	"testing"

	"inferyard/internal/contracts/timing"
)

func TestPerformanceAndDistributionParity(t *testing.T) {
	distInputs := []struct {
		name     string
		n        int
		excluded int
	}{
		{"empty", 0, 2},
		{"one", 1, 0},
		{"nineteen", 19, 1},
		{"twenty_exploratory", 20, 0},
		{"twentyfive", 25, 3},
		{"hundred_full", 100, 0},
	}
	distFixtures := []map[string]any{}
	for _, di := range distInputs {
		vals := make([]any, di.n)
		for i := 0; i < di.n; i++ {
			vals[i] = float64((di.n-i)*3)/2.0 + 0.25
		}
		distFixtures = append(distFixtures, map[string]any{
			"name": di.name, "values": vals, "excluded": di.excluded,
		})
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

	parsed, raw := roundtripStrict(t, map[string]any{"dists": distFixtures, "requests": requests})
	pm := parsed.(map[string]any)
	goDists := map[string]any{}
	for _, rawD := range pm["dists"].([]any) {
		d := rawD.(map[string]any)
		rawVals := d["values"].([]any)
		fs := make([]float64, len(rawVals))
		for i, v := range rawVals {
			fs[i], _ = strictFiniteFloat(v)
		}
		excl, _ := strictInt(d["excluded"])
		goDists[d["name"].(string)] = Distribution(fs, int(excl))
	}
	reqSlice := asMapSlice(pm["requests"])
	goTimings := make([]any, len(reqSlice))
	for i, r := range reqSlice {
		goTimings[i] = RequestTiming(r)
	}
	goOut := map[string]any{
		"dists":   goDists,
		"timings": goTimings,
		"summary": SummarizePerformance(reqSlice),
	}

	pyScript := `
import json, sys
from inferyard.analysis.performance import distribution, request_timing, summarize_performance
from inferyard.contracts.validation import json_bytes

data = json.loads(sys.stdin.read())
out = {
    "dists": {d["name"]: distribution(d["values"], d["excluded"]) for d in data["dists"]},
    "timings": [request_timing(r) for r in data["requests"]],
    "summary": summarize_performance(data["requests"]),
}
sys.stdout.buffer.write(json_bytes(out))
`
	assertParity(t, "performance", goOut, runPython(t, pyScript, raw))
}

func TestThroughputParity(t *testing.T) {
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
	scenarios := []map[string]any{
		{
			"name": "valid_goodput", "complete": true,
			"thresholds": map[string]any{"quality_state": "pass", "e2e_latency_ms_max": 500},
			"requests": []any{
				mkRow(0, nil),
				mkRow(1, map[string]any{"t_terminal_ns": int64(1_800_000_000)}),
				mkRow(2, map[string]any{"quality_state": "fail"}),
				mkRow(3, map[string]any{"execution_state": "failed"}),
			},
		},
		{
			"name": "partial_tokens_and_indet", "complete": false,
			"thresholds": map[string]any{"quality_state": "pass", "e2e_latency_ms_max": 500},
			"requests": []any{
				mkRow(0, map[string]any{"completion_tokens": nil}),
				mkRow(1, map[string]any{"quality_state": "unscorable"}),
				mkRow(2, map[string]any{"t_terminal_ns": int64(1_500_000_000)}),
			},
		},
		{
			"name": "not_applicable_and_no_thresholds", "complete": true, "thresholds": nil,
			"requests": []any{mkRow(0, map[string]any{"quality_state": "not_applicable"})},
		},
		{"name": "no_thresholds", "complete": true, "thresholds": nil, "requests": []any{mkRow(0, nil)}},
		{"name": "empty", "complete": false, "thresholds": nil, "requests": []any{}},
		{"name": "bad_window", "complete": false, "thresholds": nil, "requests": []any{mkRow(0, map[string]any{"t_terminal_ns": int64(0)})}},
	}

	parsed, raw := roundtripStrict(t, map[string]any{
		"run": sampleRun("phase2.v1"), "evidence": sampleEvidence(), "scenarios": scenarios,
	})
	pm := parsed.(map[string]any)
	run := asMap(pm["run"])
	ev := asMapSlice(pm["evidence"])
	goOut := map[string]any{}
	for _, rawSc := range pm["scenarios"].([]any) {
		sc := rawSc.(map[string]any)
		var th map[string]any
		if sc["thresholds"] != nil {
			th = asMap(sc["thresholds"])
		}
		items, err := ThroughputObservations(ThroughputInput{
			Run: run, WorkloadID: "wl-1", Evidence: ev,
			Complete: asBool(sc["complete"]), Thresholds: th,
		}, asMapSlice(sc["requests"]))
		if err != nil {
			t.Fatalf("scenario %s: %v", sc["name"], err)
		}
		goOut[asString(sc["name"])] = items
	}

	pyScript := `
import json, sys
from inferyard.analysis.throughput_observations import ThroughputInput, throughput_observations
from inferyard.contracts.validation import json_bytes

d = json.loads(sys.stdin.read())
out = {
    sc["name"]: throughput_observations(
        ThroughputInput(d["run"], "wl-1", d["evidence"], sc["complete"], sc["thresholds"]),
        sc["requests"],
    )
    for sc in d["scenarios"]
}
sys.stdout.buffer.write(json_bytes(out))
`
	assertParity(t, "throughput", goOut, runPython(t, pyScript, raw))
}

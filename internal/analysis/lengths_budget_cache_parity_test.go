package analysis

import (
	"strings"
	"testing"

	"inferyard/internal/contracts/timing"
)

func TestLengthsPositionsBudgetCacheParity(t *testing.T) {
	hashA, hashB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	selected := []string{"c-100", "c-20", "c-unv"}
	budgets := map[string]any{
		"definition": TokenBudgetsDefinition,
		"entries": []any{
			map[string]any{"phase": "probe", "case_id": nil, "budget": map[string]any{"verification": "verified"}},
			map[string]any{"phase": "formal", "case_id": "c-100", "budget": map[string]any{"verification": "verified", "source": TokenSource, "input_tokens": 100, "output_budget": 32, "template_prompt_sha256": hashA}},
			map[string]any{"phase": "formal", "case_id": "c-20", "budget": map[string]any{"verification": "verified", "source": TokenSource, "input_tokens": 20, "output_budget": 32, "template_prompt_sha256": hashB}},
			map[string]any{"phase": "formal", "case_id": "c-unv", "budget": map[string]any{"verification": "unverified", "source": TokenSource, "input_tokens": 50, "output_budget": 32, "template_prompt_sha256": hashA}},
		},
	}
	workloadPos := map[string]any{
		"workload_id": "wl-pos", "purpose": "position",
		"protocol": map[string]any{"kind": "fixed"},
		"input_target_tokens": 100, "input_tolerance_tokens": 10, "output_budget_tokens": 32,
		"position_cases": []any{
			map[string]any{"case_id": "c-100", "family_id": "fam1", "task_kind": "retrieval", "prompt_sha256": hashA, "body_start": 0, "body_end": 90, "evidence_spans": []any{map[string]any{"start": 5, "end": 15}}},
			map[string]any{"case_id": "c-20", "family_id": "fam1", "task_kind": "multi", "prompt_sha256": hashB, "body_start": 10, "body_end": 100, "evidence_spans": []any{map[string]any{"start": 45, "end": 55}, map[string]any{"start": 80, "end": 90}}},
			map[string]any{"case_id": "c-unv", "family_id": "fam2", "task_kind": "retrieval", "prompt_sha256": hashA, "body_start": 0, "body_end": 90, "evidence_spans": []any{map[string]any{"start": 70, "end": 80}}},
		},
	}
	workloadStrict := map[string]any{
		"workload_id": "wl-strict", "purpose": "performance", "output_mode": FixedOutputMode,
		"protocol": map[string]any{"kind": "fixed"}, "output_budget_tokens": 32,
	}
	cases := []map[string]any{
		{"case_id": "c-100", "category": "qa", "rules": map[string]any{"output_target_tokens": 16}},
		{"case_id": "c-20", "category": "qa", "rules": map[string]any{}},
		{"case_id": "c-unv", "category": "qa", "rules": map[string]any{"output_target_tokens": 32}},
	}
	reqs := []map[string]any{
		{"case_id": "c-100", "category": "qa", "request_id": "r1", "execution_state": "completed", "raw_finish_reason": "length", "budget_exhausted": true, "completion_tokens": 32, "token_source": "endpoint.usage", "token_scope": "completion_tokens", "t_send_ns": 0, "t_terminal_ns": 500_000_000, "score": makeTestScore("qa", "pass", nil)},
		{"case_id": "c-20", "category": "qa", "request_id": "r2", "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false, "completion_tokens": 10, "token_source": "endpoint.usage", "token_scope": "completion_tokens", "t_send_ns": 500_000_000, "t_terminal_ns": 900_000_000, "score": makeTestScore("qa", "fail", nil)},
		{"case_id": "c-unv", "category": "qa", "request_id": nil, "execution_state": "not_executed"},
	}
	cacheEvents := []map[string]any{
		{"event_type": "request_started", "request_id": "r1", "phase": "formal", "data": map[string]any{"case_id": "c-100"}},
		{"event_type": "engine_timings", "request_id": "r1", "data": timing.CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 100, "prompt_ms": 50, "predicted_n": 10, "predicted_ms": 50}, true)},
		{"event_type": "request_finished", "request_id": "r1", "data": map[string]any{"execution_state": "completed"}},
		{"event_type": "request_started", "request_id": "r2", "phase": "formal", "data": map[string]any{"case_id": "c-20"}},
		{"event_type": "engine_timings", "request_id": "r2", "data": timing.CaptureTimings(map[string]any{"cache_n": 10, "prompt_n": 10, "prompt_ms": 20, "predicted_n": 10, "predicted_ms": 50}, true)},
		{"event_type": "request_finished", "request_id": "r2", "data": map[string]any{"execution_state": "completed"}},
	}
	cacheCfgDisabled := map[string]any{"conditions": map[string]any{"cache_policy": "disabled"}}
	cacheCfgEnabled := map[string]any{"conditions": map[string]any{"cache_policy": "enabled"}}

	fixture := map[string]any{
		"run": sampleRun("phase2.v1"), "evidence": sampleEvidence(),
		"selected": selected, "budgets": budgets, "wl_pos": workloadPos, "wl_strict": workloadStrict,
		"cases": cases, "requests": reqs, "cache_events": cacheEvents,
		"cfg_dis": cacheCfgDisabled, "cfg_en": cacheCfgEnabled,
	}
	parsed, raw := roundtripStrict(t, fixture)
	pm := parsed.(map[string]any)
	run, ev := asMap(pm["run"]), asMapSlice(pm["evidence"])
	reqSlice, caseSlice := asMapSlice(pm["requests"]), asMapSlice(pm["cases"])

	counts, err := BindTokenCounts(selected, pm["budgets"], 32)
	if err != nil {
		t.Fatalf("BindTokenCounts: %v", err)
	}
	lenSum, lenObs, err := InputLengthSummary(run, asMap(pm["wl_pos"]), reqSlice, counts, ev, true, nil)
	if err != nil {
		t.Fatalf("InputLengthSummary: %v", err)
	}
	posSum, posObs, err := PositionSummary(run, asMap(pm["wl_pos"]), reqSlice, counts, ev, true)
	if err != nil {
		t.Fatalf("PositionSummary: %v", err)
	}
	x03Nat, err := OutputBudgetObservations(run, asMap(pm["wl_pos"]), caseSlice, reqSlice, ev, true)
	if err != nil {
		t.Fatalf("OutputBudgetObservations nat: %v", err)
	}
	x03Strict, err := OutputBudgetObservations(run, asMap(pm["wl_strict"]), caseSlice, reqSlice, ev, true)
	if err != nil {
		t.Fatalf("OutputBudgetObservations strict: %v", err)
	}
	countsAny := map[string]any{}
	for k, v := range counts {
		countsAny[k] = v
	}
	goOut := map[string]any{
		"counts": countsAny, "target_check": CheckInputTarget(asMap(pm["wl_pos"]), selected, counts),
		"len_sum": lenSum, "len_obs": lenObs, "pos_sum": posSum, "pos_obs": posObs,
		"x03_nat": x03Nat, "x03_strict": x03Strict,
		"cache_dis": CacheSeries(asMapSlice(pm["cache_events"]), asMap(pm["cfg_dis"]), reqSlice, true),
		"cache_en":  CacheSeries(asMapSlice(pm["cache_events"]), asMap(pm["cfg_en"]), reqSlice, true),
	}

	pyScript := `
import json, sys
from inferyard.analysis.input_lengths import bind_token_counts, check_input_target, input_length_summary, position_summary
from inferyard.analysis.output_budget import output_budget_observations
from inferyard.analysis.cache_observations import cache_series
from inferyard.contracts.validation import json_bytes

d = json.loads(sys.stdin.read())
counts = bind_token_counts(d["selected"], d["budgets"], 32)
len_sum, len_obs = input_length_summary(d["run"], d["wl_pos"], d["requests"], counts, d["evidence"], complete=True)
pos_sum, pos_obs = position_summary(d["run"], d["wl_pos"], d["requests"], counts, d["evidence"], complete=True)
out = {
    "counts": counts,
    "target_check": check_input_target(d["wl_pos"], d["selected"], counts),
    "len_sum": len_sum, "len_obs": len_obs,
    "pos_sum": pos_sum, "pos_obs": pos_obs,
    "x03_nat": output_budget_observations(d["run"], d["wl_pos"], d["cases"], d["requests"], d["evidence"], complete=True),
    "x03_strict": output_budget_observations(d["run"], d["wl_strict"], d["cases"], d["requests"], d["evidence"], complete=True),
    "cache_dis": cache_series(d["cache_events"], d["cfg_dis"], d["requests"], build_verified=True),
    "cache_en": cache_series(d["cache_events"], d["cfg_en"], d["requests"], build_verified=True),
}
sys.stdout.buffer.write(json_bytes(out))
`
	assertParity(t, "lengths_positions_budget_cache", goOut, runPython(t, pyScript, raw))

	if _, err := BindTokenCounts([]string{"a"}, map[string]any{"definition": TokenBudgetsDefinition, "entries": []any{}}, 32); err == nil || err.Error() != "template_token_inventory_mismatch" {
		t.Fatalf("expected template_token_inventory_mismatch, got %v", err)
	}
}

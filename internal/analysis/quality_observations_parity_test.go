package analysis

import "testing"

func TestQualityAndCoreObservationsContracts(t *testing.T) {
	cases := []map[string]any{
		{"case_id": "inst-1", "category": "instruction", "rules": map[string]any{
			"literal_contains": []any{"alpha"}, "literal_forbidden": []any{"beta"},
			"nonempty_line_count": 2, "min_chars": 5, "max_chars": nil,
			"regex_matches": []any{"^a"}, "regex_forbidden": []any{},
			"line_prefixes": []any{}, "line_suffixes": []any{"!"},
		}},
		{"case_id": "ext-1", "category": "extraction", "rules": map[string]any{
			"fields": map[string]any{"a": map[string]any{"type": "string", "value": "x"}, "b": map[string]any{"type": "integer", "value": 1}},
		}},
		{"case_id": "str-1", "category": "structured", "rules": map[string]any{"fields": []any{"$.a", "$.b"}}},
		{"case_id": "qa-1", "category": "qa", "rules": map[string]any{"answers": []any{"yes"}, "normalization": "strip"}},
		{"case_id": "qa-2", "category": "qa", "rules": map[string]any{"answers": []any{"no"}, "normalization": "strip"}},
		{"case_id": "math-1", "category": "math", "rules": map[string]any{"expected": 42}},
		{"case_id": "cls-1", "category": "classification", "rules": map[string]any{"labels": []any{"pos", "neg", "neu"}, "expected": "pos"}},
		{"case_id": "cls-2", "category": "classification", "rules": map[string]any{"labels": []any{"pos", "neg", "neu"}, "expected": "neg"}},
		{"case_id": "cls-3", "category": "classification", "rules": map[string]any{"labels": []any{"pos", "neg", "neu"}, "expected": "pos"}},
		{"case_id": "perf-1", "category": "performance", "rules": map[string]any{"output_target_tokens": 16}},
		{"case_id": "svg-1", "category": "svg", "rules": map[string]any{}},
	}
	requests := []map[string]any{
		{
			"case_id": "inst-1", "category": "instruction", "request_id": "r-inst",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 0, "t_first_content_ns": 100_000_000, "t_first_answer_ns": 150_000_000, "t_terminal_ns": 500_000_000,
			"completion_tokens": 20, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("instruction", "pass", map[string]any{
				"constraint_results": []any{
					map[string]any{"rule": "c1", "passed": true},
					map[string]any{"rule": "c2", "passed": true},
					map[string]any{"rule": "c3", "passed": true},
					map[string]any{"rule": "c4", "passed": true},
					map[string]any{"rule": "c5", "passed": true},
					map[string]any{"rule": "c6", "passed": true},
				},
			}),
		},
		{
			"case_id": "ext-1", "category": "extraction", "request_id": "r-ext",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 500_000_000, "t_first_content_ns": 600_000_000, "t_first_answer_ns": 650_000_000, "t_terminal_ns": 1_000_000_000,
			"completion_tokens": 30, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("extraction", "fail", map[string]any{
				"json_parse_ok": true, "schema_ok": false,
				"field_results": []any{
					map[string]any{"path": "a", "passed": true},
					map[string]any{"path": "b", "passed": false},
				},
			}),
		},
		{
			"case_id": "str-1", "category": "structured", "request_id": "r-str",
			"execution_state": "completed", "budget_exhausted": true,
			"t_send_ns": 1_000_000_000, "t_first_content_ns": 1_100_000_000, "t_first_answer_ns": 1_200_000_000, "t_terminal_ns": 2_000_000_000,
			"completion_tokens": 50, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("structured", "pass", map[string]any{
				"json_parse_ok": nil, "schema_ok": true,
				"field_results": []any{
					map[string]any{"path": "$.a", "passed": true},
					map[string]any{"path": "$.b", "passed": true},
				},
			}),
		},
		{
			"case_id": "qa-1", "category": "qa", "request_id": "r-qa1",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 2_000_000_000, "t_first_content_ns": 2_100_000_000, "t_first_answer_ns": 2_150_000_000, "t_terminal_ns": 2_500_000_000,
			"completion_tokens": 5, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("qa", "pass", nil),
		},
		{
			"case_id": "qa-2", "category": "qa", "request_id": "r-qa2",
			"execution_state": "failed", "error_category": "total_timeout", "budget_exhausted": false,
			"t_send_ns": 2_500_000_000, "t_first_content_ns": 2_600_000_000, "t_first_answer_ns": nil, "t_terminal_ns": 3_500_000_000,
			"completion_tokens": nil, "token_source": nil, "token_scope": nil,
		},
		{
			"case_id": "math-1", "category": "math", "request_id": "r-math",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 3_500_000_000, "t_first_content_ns": 3_600_000_000, "t_first_answer_ns": 3_700_000_000, "t_terminal_ns": 4_000_000_000,
			"completion_tokens": 12, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("math", "pass", nil),
		},
		{
			"case_id": "cls-1", "category": "classification", "request_id": "r-cls1",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 4_000_000_000, "t_first_content_ns": 4_050_000_000, "t_first_answer_ns": 4_060_000_000, "t_terminal_ns": 4_200_000_000,
			"completion_tokens": 3, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("classification", "pass", map[string]any{"expected_label": "pos", "predicted_label": "pos"}),
		},
		{
			"case_id": "cls-2", "category": "classification", "request_id": "r-cls2",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 4_200_000_000, "t_first_content_ns": 4_250_000_000, "t_first_answer_ns": 4_260_000_000, "t_terminal_ns": 4_400_000_000,
			"completion_tokens": 3, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
			"score": makeTestScore("classification", "fail", map[string]any{"expected_label": "neg", "predicted_label": "pos"}),
		},
		{
			"case_id": "cls-3", "category": "classification", "request_id": "r-cls3",
			"execution_state": "failed", "error_category": "http_500", "budget_exhausted": false,
			"t_send_ns": 4_400_000_000, "t_first_content_ns": nil, "t_first_answer_ns": nil, "t_terminal_ns": 4_500_000_000,
		},
		{
			"case_id": "perf-1", "category": "performance", "request_id": "r-perf",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 4_500_000_000, "t_first_content_ns": 4_550_000_000, "t_first_answer_ns": 4_560_000_000, "t_terminal_ns": 5_000_000_000,
			"completion_tokens": 16, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
		},
		{
			"case_id": "svg-1", "category": "svg", "request_id": "r-svg",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 5_000_000_000, "t_first_content_ns": 5_100_000_000, "t_first_answer_ns": 5_150_000_000, "t_terminal_ns": 5_500_000_000,
			"completion_tokens": 25, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
		},
	}

	casesInc := append([]map[string]any{}, cases[:2]...)
	casesInc = append(casesInc, map[string]any{"case_id": "qa-unseen", "category": "qa", "rules": map[string]any{"answers": []any{"ok"}, "normalization": "strip"}})
	reqsInc := []map[string]any{
		{
			"case_id": "inst-1", "category": "instruction", "request_id": "ri-1",
			"execution_state": "completed", "budget_exhausted": false,
			"t_send_ns": 0, "t_terminal_ns": 100_000_000,
			"score": makeTestScore("instruction", "unscorable", map[string]any{"reason": "empty_output"}),
		},
		{
			"case_id": "ext-1", "category": "extraction", "request_id": "ri-2",
			"execution_state": "cancelled", "budget_exhausted": true,
		},
	}

	fixture := map[string]any{
		"run": sampleRun("phase2.v1"), "run_ver_diff": sampleRun("phase2.v99"),
		"evidence": sampleEvidence(), "cases": cases, "requests": requests,
		"cases_inc": casesInc, "requests_inc": reqsInc,
	}
	parsed, _ := roundtripStrict(t, fixture)
	pm := parsed.(map[string]any)
	run, runDiff := asMap(pm["run"]), asMap(pm["run_ver_diff"])
	ev := asMapSlice(pm["evidence"])
	cSlice, rSlice := asMapSlice(pm["cases"]), asMapSlice(pm["requests"])
	cInc, rInc := asMapSlice(pm["cases_inc"]), asMapSlice(pm["requests_inc"])

	qFull, err := SummarizeQuality(cSlice, rSlice, true)
	if err != nil {
		t.Fatalf("SummarizeQuality full: %v", err)
	}
	assertCanonicalValid(t, "q_full", qFull)
	byCat := asMap(qFull["Q01"])
	for _, cat := range []string{"instruction", "extraction", "structured", "qa", "math", "classification"} {
		if _, ok := byCat[cat]; !ok {
			t.Fatalf("missing category %q in SummarizeQuality Q01: %#v", cat, byCat)
		}
	}
	if q06 := asMap(qFull["Q06"]); asInt64(q06["numerator"]) != 1 || asInt64(q06["denominator"]) != 2 {
		t.Fatalf("unexpected qFull Q06: %#v", q06)
	}
	if q07 := asMap(qFull["Q07"]); asInt64(q07["numerator"]) != 1 || asInt64(q07["denominator"]) != 1 {
		t.Fatalf("unexpected qFull Q07: %#v", q07)
	}

	qInc, err := SummarizeQuality(cInc, rInc, false)
	if err != nil {
		t.Fatalf("SummarizeQuality inc: %v", err)
	}
	assertCanonicalValid(t, "q_inc", qInc)
	if incInst := asMap(asMap(qInc["Q01"])["instruction"]); asInt64(incInst["unscorable"]) != 1 || asInt64(incInst["passed"]) != 0 {
		t.Fatalf("unexpected qInc instruction: %#v", incInst)
	}

	obsFull, err := BuildObservations(run, "wl-1", cSlice, rSlice, ev, true, false)
	if err != nil {
		t.Fatalf("BuildObservations full: %v", err)
	}
	assertCanonicalValid(t, "obs_full", obsFull)
	if len(obsFull) == 0 {
		t.Fatal("expected non-empty BuildObservations full")
	}
	obsRep, err := BuildObservations(runDiff, "wl-1", cSlice, rSlice, ev, false, true)
	if err != nil {
		t.Fatalf("BuildObservations repeated: %v", err)
	}
	assertCanonicalValid(t, "obs_rep", obsRep)
	if len(obsRep) == 0 {
		t.Fatal("expected non-empty BuildObservations repeated")
	}

	badScoreReq := []map[string]any{{
		"case_id": "qa-1", "category": "qa", "execution_state": "completed",
		"score": makeTestScore("math", "pass", nil),
	}}
	if _, err := SummarizeQuality(cSlice, badScoreReq, true); err == nil {
		t.Fatal("expected ContractError on score category mismatch")
	}
}

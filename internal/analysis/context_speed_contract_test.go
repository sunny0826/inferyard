package analysis

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"inferyard/internal/evidence"
)

func TestMatchesTemplate(t *testing.T) {
	for _, tc := range [][2]string{
		{"", ""}, {"\n", ""}, {"\r\n", ""}, {"a\r\nb\r\n", "a\nb"},
		{"a\rb\r", "a\nb\n"}, {"a\nb", "a\nb"}, {"a\nb\n\n", "a\nb\n"}, {"你好\r\n世界\n", "你好\n世界"},
	} {
		if got := PrismSource(tc[0]); got != tc[1] {
			t.Fatalf("PrismSource(%q) = %q, want %q", tc[0], got, tc[1])
		}
	}

	raw := "{{ bos }}\r\nhello\r\n"
	norm := PrismSource(raw)
	model := map[string]any{"template_sha256": evidence.SHA256Bytes([]byte(raw))}
	binding := map[string]any{"profile": PrismTemplateProfile, "source": raw}

	positives := []struct {
		name  string
		props map[string]any
		bind  map[string]any
	}{
		{"direct_nil_binding", map[string]any{"chat_template": raw}, nil},
		{"pinned_prism_norm", map[string]any{"chat_template": norm, "build_info": evidence.PrismBuild}, binding},
		{"non_pinned_raw", map[string]any{"chat_template": raw, "build_info": "b10744-deadbeef0"}, binding},
		{"non_pinned_norm", map[string]any{"chat_template": norm, "build_info": "b10744-deadbeef0"}, binding},
	}
	for _, tc := range positives {
		if !MatchesTemplate(model, tc.props, tc.bind) {
			t.Fatalf("MatchesTemplate(%s) = false, want true", tc.name)
		}
	}

	negatives := []struct {
		name  string
		model map[string]any
		props map[string]any
		bind  map[string]any
	}{
		{"norm_without_binding", model, map[string]any{"chat_template": norm}, nil},
		{"pinned_raw_unnormalized", model, map[string]any{"chat_template": raw, "build_info": evidence.PrismBuild}, binding},
		{"nil_model", nil, map[string]any{"chat_template": raw}, nil},
		{"nil_props", model, nil, nil},
		{"non_string_template", model, map[string]any{"chat_template": 123}, nil},
		{"invalid_utf8", model, map[string]any{"chat_template": string([]byte{0xff, 0xfe})}, nil},
		{"empty_binding", model, map[string]any{"chat_template": raw, "build_info": evidence.PrismBuild}, map[string]any{}},
		{"wrong_profile", model, map[string]any{"chat_template": norm, "build_info": evidence.PrismBuild}, map[string]any{"profile": "other", "source": raw}},
		{"extra_binding_key", model, map[string]any{"chat_template": norm, "build_info": evidence.PrismBuild}, map[string]any{"profile": PrismTemplateProfile, "source": raw, "extra": 1}},
		{"empty_build_info", model, map[string]any{"chat_template": norm, "build_info": ""}, binding},
		{"missing_build_info", model, map[string]any{"chat_template": norm}, binding},
		{"sha_mismatch", map[string]any{"template_sha256": strings.Repeat("0", 64)}, map[string]any{"chat_template": norm, "build_info": evidence.PrismBuild}, binding},
	}
	for _, tc := range negatives {
		if MatchesTemplate(tc.model, tc.props, tc.bind) {
			t.Fatalf("MatchesTemplate(%s) = true, want false", tc.name)
		}
	}
}

func TestContextSpeedErrorDocument(t *testing.T) {
	for _, path := range []any{nil, "batch.json"} {
		if err := ValidateContextSpeedResult(ContextSpeedErrorDocument("source_hash_mismatch", path)); err != nil {
			t.Fatalf("valid error doc (%v) failed: %v", path, err)
		}
	}
	if err := ValidateContextSpeedResult(ContextSpeedErrorDocument("", nil)); err == nil {
		t.Fatal("empty error code should fail")
	}
	if err := ValidateContextSpeedResult(ContextSpeedErrorDocument("bad", "")); err == nil {
		t.Fatal("empty string source_path should fail")
	}
}

func TestContextSpeedSampleReasons(t *testing.T) {
	golden := loadGoldenCSCases(t)
	validSample := asMapSlice(asMap(golden["five_complete"].response["details"])["samples"])[0]
	if got := ContextSpeedSampleReasons(validSample, 65536); len(got) != 0 {
		t.Fatalf("valid sample reasons = %v, want empty", got)
	}
	unexecSample := asMapSlice(asMap(golden["zero_runs"].response["details"])["samples"])[0]
	wantUnexec := []string{
		"request_not_completed", "sealed_run_required", "request_missing",
		"identity_evidence_missing", "token_budget_evidence_missing",
		"request_evidence_missing", "fixed_output_evidence_missing",
		"context_unverified", "actual_input_unknown", "final_timing_missing", "metric_missing",
	}
	if got := ContextSpeedSampleReasons(unexecSample, 65536); !slices.Equal(got, wantUnexec) {
		t.Fatalf("unexec reasons = %v, want %v", got, wantUnexec)
	}
	mut := cloneAny(validSample).(map[string]any)
	asMap(asMap(mut["columns"])["prompt_length"])["value"] = 65281
	rec := asMap(asMap(asMap(mut["proof"])["final_timing"])["record"])
	rec["speculative"], rec["cache_n"], rec["prompt_n"], rec["predicted_n"] = true, 10, 65200, 128
	asMap(asMap(mut["columns"])["decode"])["value"] = nil
	wantMut := []string{
		"context_budget_exceeded", "final_timing_unqualified", "cold_cache_unproven",
		"input_token_mismatch", "fixed_output_not_reached", "metric_missing",
	}
	if got := ContextSpeedSampleReasons(mut, 65536); !slices.Equal(got, wantMut) {
		t.Fatalf("mutated reasons = %v, want %v", got, wantMut)
	}
}

func TestContextSpeedAggregateReasons(t *testing.T) {
	samples := asMapSlice(asMap(loadGoldenCSCases(t)["five_complete"].response["details"])["samples"])
	if got := ContextSpeedAggregateReasons(samples); len(got) != 0 {
		t.Fatalf("valid aggregate reasons = %v, want empty", got)
	}
	if got := ContextSpeedAggregateReasons(nil); !slices.Equal(got, []string{"cohort_mismatch", "aggregate_context_mismatch", "aggregate_prompt_length_mismatch"}) {
		t.Fatalf("empty aggregate reasons = %v", got)
	}
	sList := asMapSlice(cloneAny(samples))
	asMap(sList[0]["measurement"])["valid"] = false
	asMap(sList[1]["measurement"])["cohort_sha256"] = strings.Repeat("b", 64)
	asMap(asMap(sList[2]["columns"])["context"])["value"] = 131072
	asMap(asMap(sList[3]["columns"])["prompt_length"])["value"] = 1001
	want := []string{"five_valid_samples_required", "cohort_mismatch", "aggregate_context_mismatch", "aggregate_prompt_length_mismatch"}
	if got := ContextSpeedAggregateReasons(sList); !slices.Equal(got, want) {
		t.Fatalf("mutated aggregate reasons = %v, want %v", got, want)
	}
	asMap(sList[4]["measurement"])["cohort_sha256"] = nil
	want[1] = "cohort_unknown"
	if got := ContextSpeedAggregateReasons(sList); !slices.Equal(got, want) {
		t.Fatalf("null cohort reasons = %v, want %v", got, want)
	}
}

func TestContextSpeedGoldenContractResponses(t *testing.T) {
	cases := loadGoldenCSCaseList(t)
	if len(cases) < 20 {
		t.Fatalf("expected >= 20 golden cases, got %d", len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateContextSpeedResponse(tc.response, tc.exitCode)
			if tc.valid && err != nil {
				t.Fatalf("expected valid, got: %v", err)
			}
			if !tc.valid {
				var ce *ContractError
				if !errors.As(err, &ce) {
					t.Fatalf("expected *ContractError, got %T: %v", err, err)
				}
			}
		})
	}
}

func TestContextSpeedValidateResultEdgeCases(t *testing.T) {
	base := asMap(loadGoldenCSCases(t)["five_complete"].response["details"])
	if err := ValidateContextSpeedResult(nil); err == nil {
		t.Fatal("nil doc must fail")
	}
	badVer := cloneAny(base).(map[string]any)
	badVer["schema_version"] = 2
	if err := ValidateContextSpeedResult(badVer); err == nil {
		t.Fatal("schema_version=2 must fail")
	}
	floatInt := cloneAny(base).(map[string]any)
	asMap(floatInt["metadata"])["selected_context_tokens"] = 65536.0
	if err := ValidateContextSpeedResult(floatInt); err == nil {
		t.Fatal("float64 for integer field must fail")
	}
	badPath := cloneAny(base).(map[string]any)
	asMap(asMap(badPath["source"])["batch_metadata"])["path"] = "../batch.json"
	assertCSReason(t, ValidateContextSpeedResult(badPath), "evidence_path_invalid")

	nonPrism := cloneAny(base).(map[string]any)
	s0 := asMapSlice(nonPrism["samples"])[0]
	asMap(asMap(asMap(s0["proof"])["final_timing"])["record"])["definition"] = "llama_cpp.server.timings.v1"
	assertCSReason(t, ValidateContextSpeedResult(nonPrism), "timing_record_inconsistent")
}

func TestContextSpeedValidateResultBindings(t *testing.T) {
	golden := loadGoldenCSCases(t)
	details := asMap(golden["five_complete"].response["details"])
	plan, runs := syntheticPlanAndRuns(details)
	if err := ValidateContextSpeedResultBindings(details, plan, runs); err != nil {
		t.Fatalf("valid bindings failed: %v", err)
	}
	assertCSReason(t, ValidateContextSpeedResultBindings(ContextSpeedErrorDocument("bad", nil), plan, runs), "readable_result_required")
	if err := ValidateContextSpeedResultBindings(asMap(golden["zero_runs"].response["details"]), plan, map[string]map[string]any{}); err != nil {
		t.Fatalf("zero_runs bindings failed: %v", err)
	}
	planCases := []struct {
		name   string
		mutate func(p map[string]any, r map[string]map[string]any)
		reason string
	}{
		{"profile", func(p map[string]any, _ map[string]map[string]any) { asMap(p["experiment"])["profile"] = "other" }, "profile_mismatch"},
		{"plan_hash", func(p map[string]any, _ map[string]map[string]any) { p["plan_sha256"] = strings.Repeat("b", 64) }, "source_plan_mismatch"},
		{"workload", func(p map[string]any, _ map[string]map[string]any) {
			asMapSlice(asMap(p["experiment"])["workloads"])[0]["workload_id"] = "w2"
		}, "source_workload_mismatch"},
		{"trial_count", func(p map[string]any, _ map[string]map[string]any) { p["trials"] = asMapSlice(p["trials"])[:4] }, "source_trials_mismatch"},
		{"trial_case", func(p map[string]any, _ map[string]map[string]any) {
			asMapSlice(p["trials"])[0]["case_order"] = []any{"context-speed-128k"}
		}, "source_trial_mismatch"},
		{"missing_run", func(_ map[string]any, r map[string]map[string]any) { delete(r, "run-2") }, "source_run_missing"},
		{"migrated_run", func(_ map[string]any, r map[string]map[string]any) { r["run-0"]["origin"] = "migrated" }, "source_run_mismatch"},
		{"bad_lineage", func(_ map[string]any, r map[string]map[string]any) { r["run-0"]["relation"] = "resume" }, "invalid run lineage"},
	}
	for _, tc := range planCases {
		p := cloneAny(plan).(map[string]any)
		r := cloneRunMap(runs)
		tc.mutate(p, r)
		assertCSReason(t, ValidateContextSpeedResultBindings(details, p, r), tc.reason)
	}
}

func TestContextSpeedValidateResponseEdgeCases(t *testing.T) {
	errEnv := map[string]any{
		"command": "speed-results", "status": "error", "completeness": "incomplete",
		"run_id": nil, "evidence_dir": nil, "limitations": []string{},
		"details": ContextSpeedErrorDocument("context_speed_batch_required", nil),
	}
	if err := ValidateContextSpeedResponse(errEnv, 2); err != nil {
		t.Fatalf("error envelope exit 2 failed: %v", err)
	}
	respCases := []struct {
		name     string
		exitCode int
		mutate   func(map[string]any)
		reason   string
	}{
		{"bad_err_exit", 3, func(map[string]any) {}, "error_response_mismatch"},
		{"bad_err_path", 4, func(m map[string]any) { m["evidence_dir"] = 123 }, "response_path_invalid"},
		{"bad_limits", 2, func(m map[string]any) { m["limitations"] = []any{1} }, "response_limitations_invalid"},
		{"missing_key", 2, func(m map[string]any) { delete(m, "run_id") }, "response_fields_mismatch"},
		{"wrong_cmd", 2, func(m map[string]any) { m["command"] = "verify" }, "response_identity_mismatch"},
	}
	for _, tc := range respCases {
		env := cloneAny(errEnv).(map[string]any)
		tc.mutate(env)
		assertCSReason(t, ValidateContextSpeedResponse(env, tc.exitCode), tc.reason)
	}
	golden := loadGoldenCSCases(t)
	five := cloneAny(golden["five_complete"].response).(map[string]any)
	five["evidence_dir"] = ""
	assertCSReason(t, ValidateContextSpeedResponse(five, 0), "response_path_invalid")
	assertCSReason(t, ValidateContextSpeedResponse(golden["zero_runs"].response, 1), "partial_response_mismatch")
}

package analysis

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

func freezeAnalysisPlan(t *testing.T, exp, cfg, bnd map[string]any, stgDir, planDir, sourceDir string) string {
	t.Helper()
	_ = os.MkdirAll(stgDir, 0o755)
	c := cloneAnyTest(cfg).(map[string]any)
	asMap(c["bundle"])["path"] = "b.json"
	cr, err := canonicaljson.MarshalCompact(c)
	if err != nil {
		t.Fatal(err)
	}
	br, err := canonicaljson.MarshalCompact(bnd)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(stgDir, "c.json"), cr, 0o600)
	_ = os.WriteFile(filepath.Join(stgDir, "b.json"), br, 0o600)
	wl0 := exp["workloads"].([]any)[0].(map[string]any)
	wl0["config"] = map[string]any{"path": "c.json", "sha256": evidence.SHA256Bytes(cr)}
	wl0["bundle"] = map[string]any{"path": "b.json", "sha256": evidence.SHA256Bytes(br)}
	ef := filepath.Join(stgDir, "e.json")
	er, _ := canonicaljson.MarshalCompact(exp)
	_ = os.WriteFile(ef, er, 0o600)
	if _, err := config.WritePlan(ef, planDir, sourceDir); err != nil {
		t.Fatalf("WritePlan(%s): %v", planDir, err)
	}
	return filepath.Join(planDir, "plan.json")
}

func openPureBatch(t *testing.T, batchDir, planPath, sourceID string) *config.FrozenPlan {
	t.Helper()
	frozen, err := config.ReadFrozenPlan(planPath)
	if err != nil {
		t.Fatalf("ReadFrozenPlan(%s): %v", planPath, err)
	}
	copyDirTree(t, filepath.Dir(planPath), filepath.Join(batchDir, "frozen-plan"))
	_ = os.MkdirAll(filepath.Join(batchDir, "runs"), 0o755)
	metaBytes, _ := canonicaljson.MarshalCompact(map[string]any{
		"schema_version":     evidence.SchemaVersion,
		"plan_sha256":        frozen.Plan["plan_sha256"],
		"diagnostic":         false,
		"tool_source_sha256": sourceID,
	})
	if err := os.WriteFile(filepath.Join(batchDir, "batch.json"), metaBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	return frozen
}

func emitAnalysisSpeedRun(
	t *testing.T, bdir string, plan map[string]any, loaded *config.LoadedConfig,
	idx int, tpl, tSHA, bSHA string, seal bool, cacheN int, promptMS, decodeMS float64,
) {
	t.Helper()
	cfg := cloneAnyTest(loaded.Config).(map[string]any)
	bnd := cloneAnyTest(loaded.Bundle).(map[string]any)
	trial := asMapSlice(plan["trials"])[idx]
	tid := asString(trial["trial_id"])
	rid := fmt.Sprintf("speed-run-%d", idx)
	exp := asMap(plan["experiment"])

	var targetCase map[string]any
	for _, rc := range bnd["cases"].([]any) {
		cm := rc.(map[string]any)
		if cm["case_id"] == "context-speed-64k" {
			targetCase = cm
			break
		}
	}
	cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
	runMeta := map[string]any{
		"kind": "run", "execution_mode": "experiment", "origin": "measured",
		"schema_version": evidence.SchemaVersion, "run_id": rid,
		"experiment_id": exp["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
		"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0",
		"tool_source_sha256":  strings.Repeat("2", 64),
		"definition_versions": exp["definition_versions"],
		"resumed_case_ids":    []any{}, "diagnostic": false,
	}
	selection := map[string]any{
		"schema_version": evidence.SchemaVersion, "run_id": rid, "trial_id": tid,
		"case_ids": []any{targetCase["case_id"]}, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
		"parent_events_sha256": nil,
	}
	j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: filepath.Join(bdir, "runs"), RunID: rid, RunMeta: runMeta,
		Plan: plan, Selection: selection, Config: cfg, Bundle: bnd,
		ConfigSourceBytes: cfgBytes, ConfigSourceMediaType: "application/json",
	})
	if err != nil {
		t.Fatalf("OpenTrialJournal(%s): %v", rid, err)
	}
	defer func() { _ = j.Close() }()

	ep := cfg["endpoint"]
	_ = j.Observe("service_binding", "prepare", "", map[string]any{
		"schema_version": evidence.SchemaVersion, "source": "frozen_configuration",
		"previous_endpoint": ep, "effective_endpoint": ep,
	})
	env := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "6.8.0",
		"cpu_model": "synth", "logical_cpus": int64(8), "memory_total_bytes": int64(16) << 30,
		"gpu": map[string]any{"backend": "not_used", "reason": "cpu_only_scope"},
	}
	_ = j.Observe("environment", "start", "", cloneAnyTest(env).(map[string]any))
	_ = j.Observe("environment", "end", "", cloneAnyTest(env).(map[string]any))
	model := asMap(cfg["model"])
	eng := asMap(cfg["engine"])
	_ = j.Observe("service_properties", "post_idle", "", map[string]any{
		"build_info": evidence.PrismBuild, "total_slots": int64(1),
		"default_generation_settings": map[string]any{"n_ctx": int64(65536)},
		"model_path": model["local_path"], "chat_template": tpl,
	})
	_ = j.Observe("identity", "post_probe", "", map[string]any{
		"verification": "verified", "environment": env,
		"files": []any{
			map[string]any{"path": model["template_path"], "sha256": tSHA},
			map[string]any{"path": eng["binary_path"], "sha256": bSHA},
		},
	})
	gen := asMap(cfg["generation"])
	params := map[string]any{}
	for _, k := range []string{"seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens"} {
		params[k] = map[string]any{"verification": "verified", "requested": gen[k], "effective": gen[k]}
	}
	_ = j.Observe("effective_parameters", "stream", "", map[string]any{"parameters": params})
	_ = j.Observe("token_budgets", "prepare", "", map[string]any{
		"definition": "token-budgets.v2",
		"entries": []any{map[string]any{
			"phase": "formal", "case_id": targetCase["case_id"],
			"budget": map[string]any{
				"verification": "verified", "source": "apply-template+tokenize:add_special,parse_special",
				"input_tokens": int64(100), "output_budget": int64(256), "template_prompt_sha256": strings.Repeat("3", 64),
			},
		}},
	})

	rq := rid + ":formal:1"
	wb, err := adapters.RequestBody(cfg, asString(targetCase["prompt"]), true)
	if err != nil {
		t.Fatal(err)
	}
	wb["ignore_eos"] = true
	msgSHA, _ := evidence.MessagesSHA256(wb["messages"])
	eb := map[string]any{"model": model["display_name"], "messages_sha256": msgSHA, "stream": true, "generation": gen}
	_ = j.PrepareRequest(map[string]any{"request_id": rq, "phase": "formal", "ordinal": 1, "body": wb})
	var t0, t1 int64 = 1_000_000_000, 2_000_000_000
	caseRaw, _ := canonicaljson.MarshalCompact(targetCase)
	scRes, _ := scoring.ScoreCaseBytes(caseRaw, "ok", asMap(bnd["answer_policy"]), scoring.ScorerVersion, "length")
	timings := timing.CaptureTimings(map[string]any{"cache_n": cacheN, "prompt_n": 100 - cacheN, "predicted_n": 256, "prompt_ms": promptMS, "predicted_ms": decodeMS}, true)
	for _, ev := range []map[string]any{
		{"event_type": "request_started", "phase": "formal", "request_id": rq, "monotonic_ns": t0 - 1, "data": map[string]any{"case_id": targetCase["case_id"], "plan_index": 0, "attempt": 1, "body": eb}},
		{"event_type": "arrival_capture", "phase": "formal", "request_id": rq, "monotonic_ns": t0, "data": map[string]any{"streaming": true, "source": "decoded_delta"}},
		{"event_type": "http_response", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 1, "data": map[string]any{"status_code": 200}},
		{"event_type": "block_arrived", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2, "data": map[string]any{"index": 1, "channel": "content"}},
		{"event_type": "content", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2, "data": map[string]any{"text": "ok"}},
		{"event_type": "usage", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 3, "data": map[string]any{"completion_tokens": 256, "prompt_tokens": 100, "source": "endpoint.usage", "scope": "completion_tokens"}},
		{"event_type": "finish", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 2, "data": map[string]any{"raw_finish_reason": "length"}},
		{"event_type": "engine_timings", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 1, "data": timings},
		{"event_type": "protocol_end", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{}},
		{"event_type": "request_finished", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{
			"execution_state": "completed", "raw_finish_reason": "length", "budget_exhausted": true,
			"error_category": nil, "protocol_complete": true,
			"t_send_ns": t0, "t_first_content_ns": t0 + 2, "t_first_answer_ns": t0 + 2, "t_terminal_ns": t1,
			"content": "ok", "reasoning": "", "completion_tokens": 256,
			"token_source": "endpoint.usage", "token_scope": "completion_tokens",
		}},
		{"event_type": "score", "phase": "scoring", "request_id": rq, "monotonic_ns": t1 + 1, "data": scRes},
		{"event_type": "idle_observed", "phase": "formal", "request_id": rq, "monotonic_ns": t1 + 2, "data": map[string]any{"state": "idle", "source": "/slots:is_processing"}},
	} {
		if err := j.AppendEvent(ev); err != nil {
			t.Fatalf("AppendEvent(%v): %v", ev["event_type"], err)
		}
	}
	_ = j.AppendMemory(map[string]any{
		"phase": "formal", "request_id": rq, "metric_name": "system_mem_available",
		"value": int64(8) << 30, "unit": "bytes", "source": "fixture",
		"read_started_ns": t0 + 10, "read_finished_ns": t0 + 11,
		"server_pid": nil, "process_start_ticks": nil, "missing_reason": nil,
	})
	_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": t1 + 1_000_000_000, "data": map[string]any{"reason": "plan_finished"}})
	if seal {
		if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
			t.Fatalf("Seal(%s): %v", rid, err)
		}
	}
}

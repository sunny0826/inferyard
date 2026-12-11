package progress

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/adapters"
	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	iyruntime "inferyard/internal/runtime"
	"inferyard/internal/scoring"
)

func buildContextSpeedFixture(t *testing.T, ws, resultsDir, stage string) {
	t.Helper()
	wsAbs, _ := evidence.ResolvePath(ws)
	resAbs, _ := evidence.ResolvePath(resultsDir)

	bndPath := filepath.Join(wsAbs, "bundles", "zh-context-speed.json")
	bndRaw, err := os.ReadFile(bndPath)
	if err != nil {
		t.Fatal(err)
	}
	bnd, err := bundles.ValidateBundleBytes(bndRaw)
	if err != nil {
		t.Fatal(err)
	}
	const tpl = "fixture-template"
	tSHA := evidence.SHA256Bytes([]byte(tpl))
	bSHA := strings.Repeat("1", 64)
	sSHA := strings.Repeat("2", 64)

	cfg := loadValidProgressConfig(t, bndPath, bnd["version"].(string))
	cfg["schema_version"] = evidence.SchemaVersion
	cfg["generation"] = config.ContextSpeedGeneration()
	model := cfg["model"].(map[string]any)
	model["template_sha256"] = tSHA
	model["display_name"] = "parity-speed-model"
	eng := cfg["engine"].(map[string]any)
	eng["adapter"] = "prism_llama_server_v1"
	eng["release"] = evidence.PrismBuild
	eng["binary_sha256"] = bSHA
	eng["backend"] = "cpu"
	eng["startup_args"] = []any{
		"-m", model["local_path"], "-c", "65536", "-np", "1",
		"--reasoning", "off", "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "--jinja",
	}
	cond := cfg["conditions"].(map[string]any)
	cond["context_size"] = int64(65536)
	cond["slots"] = int64(1)
	cond["cache_policy"] = "disabled"
	cond["model_loaded"] = true
	execCfg := cfg["execution"].(map[string]any)
	execCfg["repeats"] = int64(1)
	execCfg["concurrency"] = int64(1)
	execCfg["warmup_count"] = int64(0)
	execCfg["order"] = "fixed"
	execCfg["require_fresh_process"] = false

	stg := filepath.Join(wsAbs, "_cs_stg")
	if err := os.MkdirAll(stg, 0o755); err != nil {
		t.Fatal(err)
	}
	c2 := cloneAny(cfg).(map[string]any)
	c2["bundle"].(map[string]any)["path"] = "b.json"
	cr, err := canonicaljson.MarshalCompact(c2)
	if err != nil {
		t.Fatal(err)
	}
	br, err := canonicaljson.MarshalCompact(bnd)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stg, "c.json"), cr, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stg, "b.json"), br, 0o600); err != nil {
		t.Fatal(err)
	}
	exp, err := config.ContextSpeedExperiment(c2, bnd, "")
	if err != nil {
		t.Fatalf("ContextSpeedExperiment: %v", err)
	}
	wl0 := exp["workloads"].([]any)[0].(map[string]any)
	wl0["config"] = map[string]any{"path": "c.json", "sha256": evidence.SHA256Bytes(cr)}
	wl0["bundle"] = map[string]any{"path": "b.json", "sha256": evidence.SHA256Bytes(br)}
	ef := filepath.Join(stg, "e.json")
	writeJSONFile(t, ef, exp)

	planDir := filepath.Join(resAbs, "speed-plan-1")
	sourceDir := filepath.Join(wsAbs, "bound", "zh-context-speed-1")
	if _, err := config.WritePlan(ef, planDir, sourceDir); err != nil {
		t.Fatalf("WritePlan: %v", err)
	}

	if stage != "unsealed_batch" && stage != "sealed_batch" {
		return
	}
	bdir := filepath.Join(resAbs, "speed-batch-1")
	st, err := iyruntime.OpenOrCreateBatchStateWithOptions(iyruntime.BatchOpenOptions{
		PlanDir: planDir, OutputRoot: bdir, SourceIdentity: sSHA,
	})
	if err != nil {
		t.Fatalf("OpenOrCreateBatchStateWithOptions: %v", err)
	}
	var loaded *config.LoadedConfig
	for _, wl := range st.Workloads {
		loaded = wl
		break
	}
	emitContextSpeedRun(t, bdir, st.Plan, loaded, 0, tpl, tSHA, bSHA, stage == "sealed_batch")
}

func emitContextSpeedRun(t *testing.T, bdir string, plan map[string]any, loaded *config.LoadedConfig, idx int, tpl, tSHA, bSHA string, seal bool) {
	t.Helper()
	cfg := cloneAny(loaded.Config).(map[string]any)
	bn := cloneAny(loaded.Bundle).(map[string]any)
	trial := plan["trials"].([]any)[idx].(map[string]any)
	tid := trial["trial_id"].(string)
	rid := fmt.Sprintf("speed-run-%d", idx)
	exp := plan["experiment"].(map[string]any)
	planSHA, _ := plan["plan_sha256"].(string)

	var targetCase map[string]any
	for _, rc := range bn["cases"].([]any) {
		cm := rc.(map[string]any)
		if cm["case_id"] == "context-speed-64k" {
			targetCase = cm
			break
		}
	}
	if targetCase == nil {
		t.Fatal("missing context-speed-64k case")
	}
	cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
	runMeta := map[string]any{
		"kind": "run", "execution_mode": "experiment", "origin": "measured",
		"schema_version": evidence.SchemaVersion, "run_id": rid,
		"experiment_id": exp["experiment_id"], "trial_id": tid, "plan_sha256": planSHA,
		"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0",
		"tool_source_sha256":  strings.Repeat("c", 64),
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
		Plan: plan, Selection: selection, Config: cfg, Bundle: bn,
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
	_ = j.Observe("environment", "start", "", cloneAny(env).(map[string]any))
	_ = j.Observe("environment", "end", "", cloneAny(env).(map[string]any))
	model := cfg["model"].(map[string]any)
	eng := cfg["engine"].(map[string]any)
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
	gen := cfg["generation"].(map[string]any)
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
	wb, err := adapters.RequestBody(cfg, targetCase["prompt"].(string), true)
	if err != nil {
		t.Fatal(err)
	}
	wb["ignore_eos"] = true
	msgSHA, err := evidence.MessagesSHA256(wb["messages"])
	if err != nil {
		t.Fatal(err)
	}
	eb := map[string]any{"model": model["display_name"], "messages_sha256": msgSHA, "stream": true, "generation": gen}
	if err := j.PrepareRequest(map[string]any{"request_id": rq, "phase": "formal", "ordinal": 1, "body": wb}); err != nil {
		t.Fatal(err)
	}
	var t0, t1 int64 = 1_000_000_000, 2_000_000_000
	caseRaw, _ := canonicaljson.MarshalCompact(targetCase)
	scoreDoc, err := scoring.ScoreCaseBytes(caseRaw, "ok", bn["answer_policy"].(map[string]any), scoring.ScorerVersion, "length")
	if err != nil {
		t.Fatal(err)
	}
	timings := timing.CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 100, "predicted_n": 256, "prompt_ms": 400.0, "predicted_ms": 500.0}, true)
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
		{"event_type": "score", "phase": "scoring", "request_id": rq, "monotonic_ns": t1 + 1, "data": scoreDoc},
		{"event_type": "idle_observed", "phase": "formal", "request_id": rq, "monotonic_ns": t1 + 2, "data": map[string]any{"state": "idle", "source": "/slots:is_processing"}},
	} {
		if err := j.AppendEvent(ev); err != nil {
			t.Fatalf("AppendEvent(%v): %v", ev["event_type"], err)
		}
	}
	if err := j.AppendMemory(map[string]any{
		"phase": "formal", "request_id": rq, "metric_name": "system_mem_available",
		"value": int64(8) << 30, "unit": "bytes", "source": "fixture",
		"read_started_ns": t0 + 10, "read_finished_ns": t0 + 11,
		"server_pid": nil, "process_start_ticks": nil, "missing_reason": nil,
	}); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendEvent(map[string]any{
		"event_type": "run_stopped", "phase": "finalizing", "request_id": nil,
		"monotonic_ns": t1 + 1_000_000_000, "data": map[string]any{"reason": "plan_finished"},
	}); err != nil {
		t.Fatal(err)
	}
	if seal {
		if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
			t.Fatalf("Seal(%s): %v", rid, err)
		}
	}
}

func TestInspectWorkspaceContextSpeed(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "speed-ws")
	extRes := filepath.Join(base, "speed-ext-results")
	initTestWorkspace(t, ws, "zh-context-speed")
	writeJSONFile(t, filepath.Join(ws, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})

	docCandMissing := inspectWorkspaceOK(t, "context-speed-candidate-missing", InspectOptions{Workspace: ws, Results: extRes})
	if docCandMissing["next_action"] != "prepare_candidate" {
		t.Fatalf("expected prepare_candidate, got %v", docCandMissing["next_action"])
	}

	candPath := filepath.Join(ws, "candidates", "zh-context-speed-1", "candidate.toml")
	writeTextFile(t, candPath, "# candidate\n")
	writeJSONFile(t, filepath.Join(ws, "candidates", "zh-context-speed-1", "preparation.json"), map[string]any{
		"kind":           "config_candidate.v1",
		"schema_version": 3,
		"bundle":         filepath.Join(ws, "bundles", "zh-context-speed.json"),
		"candidate":      candPath,
	})
	cfgPath := filepath.Join(ws, "bound", "zh-context-speed-1", "config.toml")
	writeTextFile(t, cfgPath, "# bound\n")
	writeJSONFile(t, filepath.Join(ws, "bound", "zh-context-speed-1", "preparation.json"), map[string]any{
		"kind":           "config_binding.v1",
		"schema_version": 3,
		"candidate":      candPath,
		"config":         cfgPath,
	})
	docPlanMissing := inspectWorkspaceOK(t, "context-speed-plan-missing", InspectOptions{Workspace: ws, Results: extRes})
	if docPlanMissing["next_action"] != "freeze_plan" {
		t.Fatalf("expected freeze_plan, got %v", docPlanMissing["next_action"])
	}

	buildContextSpeedFixture(t, ws, extRes, "unsealed_batch")
	docUnsealed := inspectWorkspaceOK(t, "context-speed-unsealed-batch", InspectOptions{Workspace: ws, Results: extRes})
	if docUnsealed["next_action"] != "run" {
		t.Fatalf("expected next_action=run while speed batch unsealed, got %v", docUnsealed["next_action"])
	}

	wsSealed := filepath.Join(base, "speed-ws-sealed")
	resSealed := filepath.Join(wsSealed, "results")
	initTestWorkspace(t, wsSealed, "zh-context-speed")
	writeJSONFile(t, filepath.Join(wsSealed, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})
	buildContextSpeedFixture(t, wsSealed, resSealed, "sealed_batch")
	docSealed := inspectWorkspaceOK(t, "context-speed-sealed-batch", InspectOptions{Workspace: wsSealed})
	if docSealed["next_action"] != "speed_results" {
		t.Fatalf("expected next_action=speed_results, got %v", docSealed["next_action"])
	}
}

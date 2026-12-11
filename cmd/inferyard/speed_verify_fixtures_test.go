package main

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
	rt "inferyard/internal/runtime"
	"inferyard/internal/scoring"
)

func buildSpeedVerifyFixtures(t *testing.T, root string) map[string]string {
	t.Helper()
	base := canonicalTempDir(t)
	lb := loadBaseFixtureConfig(t, root)
	const tpl = "fixture-template"
	tSHA, bSHA, sSHA := evidence.SHA256Bytes([]byte(tpl)), strings.Repeat("1", 64), strings.Repeat("2", 64)

	wDir := filepath.Join(base, "w")
	if err := os.MkdirAll(wDir, 0o755); err != nil {
		t.Fatal(err)
	}
	rawSB, err := bundles.BundleBytes("zh-context-speed")
	if err != nil {
		t.Fatal(err)
	}
	sbPath := filepath.Join(wDir, "b.json")
	if err := os.WriteFile(sbPath, rawSB, 0o600); err != nil {
		t.Fatal(err)
	}
	sbDoc, err := canonicaljson.ParseStrict(rawSB)
	if err != nil {
		t.Fatal(err)
	}
	bnd := sbDoc.(map[string]any)

	c := cloneMapJSON(t, lb.Config)
	c["schema_version"] = int64(evidence.SchemaVersion)
	c["generation"] = config.ContextSpeedGeneration()
	mdl := c["model"].(map[string]any)
	mdl["template_sha256"] = tSHA
	mdl["display_name"] = "parity-speed-model"
	eng := c["engine"].(map[string]any)
	eng["binary_sha256"] = bSHA
	eng["startup_args"] = []any{
		"--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0",
		"-m", mdl["local_path"], "-c", "65536", "-np", "1", "--reasoning", "off",
	}
	cond := c["conditions"].(map[string]any)
	cond["context_size"], cond["slots"], cond["cache_policy"], cond["model_loaded"] = int64(65536), int64(1), "disabled", true
	ex := c["execution"].(map[string]any)
	ex["repeats"], ex["concurrency"], ex["warmup_count"], ex["order"], ex["timeout_seconds"] = int64(1), int64(1), int64(0), "fixed", int64(3)
	c["output"].(map[string]any)["root"] = wDir
	c["bundle"] = map[string]any{"path": sbPath, "version": config.ContextSpeedBundleVersion}

	csExp, err := config.ContextSpeedExperiment(c, bnd, "")
	if err != nil {
		t.Fatalf("ContextSpeedExperiment: %v", err)
	}
	spDir := filepath.Join(base, "sp")
	sp := freezeExperimentPlanFixture(t, csExp, c, bnd, filepath.Join(wDir, "s"), spDir, wDir)

	scCtx := scoring.NewContext()
	if _, err := scCtx.PrepareBundleBytes(rawSB); err != nil {
		t.Fatal(err)
	}
	scoreOK, err := scCtx.Score("context-speed-64k", "ok", bnd["answer_policy"].(map[string]any), scoring.ScorerVersion, "length")
	if err != nil {
		t.Fatal(err)
	}

	mkRun := func(bdir string, state *rt.BatchState, idx int, seal bool, cn int64, pms, dms float64) {
		wid := state.Plan["experiment"].(map[string]any)["workloads"].([]any)[0].(map[string]any)["workload_id"].(string)
		loaded := state.Workloads[wid]
		cfg, lbnd := loaded.Config, loaded.Bundle
		rid := fmt.Sprintf("speed-run-%d", idx)
		var targetCase map[string]any
		for _, item := range lbnd["cases"].([]any) {
			cm := item.(map[string]any)
			if cm["case_id"] == "context-speed-64k" {
				targetCase = cm
				break
			}
		}
		j := openFixtureJournal(t, filepath.Join(bdir, "runs"), state.Plan, idx, cfg, lbnd, rid, "experiment")
		ep := cfg["endpoint"]
		_ = j.Observe("service_binding", "prepare", "", map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "source": "frozen_configuration",
			"previous_endpoint": ep, "effective_endpoint": ep,
		})
		envDoc := map[string]any{
			"platform": "Linux", "architecture": "x86_64", "kernel": "6.8.0", "cpu_model": "synth",
			"logical_cpus": int64(8), "memory_total_bytes": int64(16) << 30,
			"gpu": map[string]any{"backend": "not_used", "reason": "cpu_only_scope"},
		}
		_ = j.Observe("environment", "start", "", cloneMapJSON(t, envDoc))
		_ = j.Observe("environment", "end", "", cloneMapJSON(t, envDoc))
		_ = j.Observe("service_properties", "post_idle", "", map[string]any{
			"build_info": evidence.PrismBuild, "total_slots": int64(1),
			"default_generation_settings": map[string]any{"n_ctx": int64(65536)},
			"model_path": cfg["model"].(map[string]any)["local_path"], "chat_template": tpl,
		})
		_ = j.Observe("identity", "post_probe", "", map[string]any{
			"verification": "verified", "environment": envDoc,
			"files": []any{
				map[string]any{"path": cfg["model"].(map[string]any)["template_path"], "sha256": tSHA},
				map[string]any{"path": cfg["engine"].(map[string]any)["binary_path"], "sha256": bSHA},
			},
		})
		gen := cfg["generation"].(map[string]any)
		effParams := map[string]any{}
		for _, k := range []string{"seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens"} {
			effParams[k] = map[string]any{"verification": "verified", "requested": gen[k], "effective": gen[k]}
		}
		_ = j.Observe("effective_parameters", "stream", "", map[string]any{"parameters": effParams})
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
		eb := map[string]any{"model": cfg["model"].(map[string]any)["display_name"], "messages_sha256": msgSHA, "stream": true, "generation": gen}
		if err := j.PrepareRequest(map[string]any{"request_id": rq, "phase": "formal", "ordinal": int64(1), "body": wb}); err != nil {
			t.Fatal(err)
		}
		t0, t1 := int64(1_000_000_000), int64(2_000_000_000)
		timings := timing.CaptureTimings(map[string]any{"cache_n": cn, "prompt_n": 100 - cn, "predicted_n": int64(256), "prompt_ms": pms, "predicted_ms": dms}, true)
		for _, ev := range []map[string]any{
			{"event_type": "request_started", "phase": "formal", "request_id": rq, "monotonic_ns": t0 - 1, "data": map[string]any{"case_id": targetCase["case_id"], "plan_index": int64(0), "attempt": int64(1), "body": eb}},
			{"event_type": "arrival_capture", "phase": "formal", "request_id": rq, "monotonic_ns": t0, "data": map[string]any{"streaming": true, "source": "decoded_delta"}},
			{"event_type": "http_response", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 1, "data": map[string]any{"status_code": int64(200)}},
			{"event_type": "block_arrived", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2, "data": map[string]any{"index": int64(1), "channel": "content"}},
			{"event_type": "content", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2, "data": map[string]any{"text": "ok"}},
			{"event_type": "usage", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 3, "data": map[string]any{"completion_tokens": int64(256), "prompt_tokens": int64(100), "source": "endpoint.usage", "scope": "completion_tokens"}},
			{"event_type": "finish", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 2, "data": map[string]any{"raw_finish_reason": "length"}},
			{"event_type": "engine_timings", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 1, "data": timings},
			{"event_type": "protocol_end", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{}},
			{"event_type": "request_finished", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{
				"execution_state": "completed", "raw_finish_reason": "length", "budget_exhausted": true,
				"error_category": nil, "protocol_complete": true, "t_send_ns": t0,
				"t_first_content_ns": t0 + 2, "t_first_answer_ns": t0 + 2, "t_terminal_ns": t1,
				"content": "ok", "reasoning": "", "completion_tokens": int64(256),
				"token_source": "endpoint.usage", "token_scope": "completion_tokens",
			}},
			{"event_type": "score", "phase": "scoring", "request_id": rq, "monotonic_ns": t1 + 1, "data": cloneMapJSON(t, scoreOK)},
			{"event_type": "idle_observed", "phase": "formal", "request_id": rq, "monotonic_ns": t1 + 2, "data": map[string]any{"state": "idle", "source": "/slots:is_processing"}},
			{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": t1 + 1_000_000_000, "data": map[string]any{"reason": "plan_finished"}},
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
		if seal {
			if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
				t.Fatal(err)
			}
		}
		if err := j.Close(); err != nil {
			t.Fatal(err)
		}
	}

	mkBatch := func(name string, n int, sealLast, gap bool) string {
		b := filepath.Join(base, name)
		state, err := rt.OpenOrCreateBatchStateWithOptions(rt.BatchOpenOptions{PlanDir: sp, OutputRoot: b, SourceIdentity: sSHA})
		if err != nil {
			t.Fatalf("OpenOrCreateBatchState(%s): %v", name, err)
		}
		ps := []float64{380.0, 400.0, 420.0, 410.0, 390.0}
		ds := []float64{480.0, 500.0, 520.0, 510.0, 490.0}
		for i := 0; i < n; i++ {
			var cn int64
			if gap && i == 0 {
				cn = 20
			}
			mkRun(b, state, i, sealLast || i < n-1, cn, ps[i], ds[i])
		}
		return b
	}

	comp := mkBatch("complete", 5, true, false)
	part := mkBatch("partial", 2, true, false)
	unseal := mkBatch("unsealed", 5, false, false)
	gaps := mkBatch("gaps", 5, true, true)

	corr := filepath.Join(base, "corrupt")
	copyDirTree(t, comp, corr)
	if err := os.WriteFile(filepath.Join(corr, "runs", "speed-run-0", "events.jsonl"), []byte("bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mutate := func(src, name, rel, key string, val any) string {
		dst := filepath.Join(base, name)
		copyDirTree(t, src, dst)
		raw, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := canonicaljson.ParseStrict(raw)
		if err != nil {
			t.Fatal(err)
		}
		doc := parsed.(map[string]any)
		doc[key] = val
		mustWriteCanonicalJSON(t, filepath.Join(dst, rel), doc)
		return dst
	}
	unsup := mutate(comp, "unsupported", "batch.json", "schema_version", int64(2))
	migr := mutate(comp, "migrated", "batch.json", "origin", "migrated")
	tamp := mutate(spDir, "tampered_plan", "plan.json", "plan_sha256", strings.Repeat("0", 64))
	badJSON := filepath.Join(base, "bad.json")
	if err := os.WriteFile(badJSON, []byte("{bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Non-speed ordinary batch.
	ow := filepath.Join(base, "ow")
	if err := os.MkdirAll(ow, 0o755); err != nil {
		t.Fatal(err)
	}
	oc := cloneMapJSON(t, lb.Config)
	oc["schema_version"] = int64(evidence.SchemaVersion)
	oc["generation"].(map[string]any)["seed_support"] = "supported"
	oc["conditions"].(map[string]any)["cache_policy"] = "disabled"
	oc["conditions"].(map[string]any)["model_loaded"] = true
	oc["output"].(map[string]any)["root"] = ow
	ob := cloneMapJSON(t, lb.Bundle)
	ob["schema_version"] = int64(evidence.SchemaVersion)
	ob["cases"] = []any{ob["cases"].([]any)[0]}
	singlePlan, err := config.CompileSinglePlan(oc, ob, "")
	if err != nil {
		t.Fatalf("CompileSinglePlan: %v", err)
	}
	op := freezeExperimentPlanFixture(t, singlePlan["experiment"].(map[string]any), oc, ob, ow, filepath.Join(base, "op"), ow)
	ns := filepath.Join(base, "non_speed")
	oState, err := rt.OpenOrCreateBatchStateWithOptions(rt.BatchOpenOptions{PlanDir: op, OutputRoot: ns, SourceIdentity: sSHA})
	if err != nil {
		t.Fatal(err)
	}
	owid := oState.Plan["experiment"].(map[string]any)["workloads"].([]any)[0].(map[string]any)["workload_id"].(string)
	oLoaded := oState.Workloads[owid]
	oj := openFixtureJournal(t, filepath.Join(ns, "runs"), oState.Plan, 0, oLoaded.Config, oLoaded.Bundle, "ord-run-0", "experiment")
	_ = oj.Observe("service_binding", "prepare", "", map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "source": "frozen_configuration",
		"previous_endpoint": oLoaded.Config["endpoint"], "effective_endpoint": oLoaded.Config["endpoint"],
	})
	_ = oj.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": int64(1_000_000_000), "data": map[string]any{"reason": "plan_finished"}})
	if _, err := oj.Seal(evidence.TrialSealOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = oj.Close()

	return map[string]string{
		"base": base, "plan_dir": spDir, "plan_file": sp,
		"tampered_plan": filepath.Join(tamp, "plan.json"), "bad_json": badJSON,
		"complete": comp, "partial": part, "unsealed": unseal, "gaps": gaps,
		"non_speed": ns, "corrupt": corr, "unsupported": unsup, "migrated": migr,
	}
}

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/analysis"
	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
)

func buildCompareVerifyFixtures(t *testing.T, root, goBin string, env []string) map[string]string {
	t.Helper()
	base := canonicalTempDir(t)
	lb := loadBaseFixtureConfig(t, root)
	cfg := cloneMapJSON(t, lb.Config)
	cfg["schema_version"] = int64(evidence.SchemaVersion)
	cfg["telemetry"].(map[string]any)["interval_ms"] = int64(100)
	cond := cfg["conditions"].(map[string]any)
	cond["cache_policy"], cond["model_loaded"], cond["require_epp_match"] = "disabled", true, false
	cfg["generation"].(map[string]any)["seed_support"] = "supported"

	rawCore, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatal(err)
	}
	parsedCore, err := canonicaljson.ParseStrict(rawCore)
	if err != nil {
		t.Fatal(err)
	}
	core := parsedCore.(map[string]any)
	var c0 map[string]any
	for _, item := range core["cases"].([]any) {
		cm := item.(map[string]any)
		if cm["category"] == "qa" {
			c0 = cloneMapJSON(t, cm)
			break
		}
	}
	bnd := cloneMapJSON(t, core)
	bnd["schema_version"] = int64(evidence.SchemaVersion)
	bnd["cases"] = []any{c0}
	cfg["bundle"].(map[string]any)["version"] = bnd["version"]

	envDoc := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "6.8",
		"cpu_model": "CPU", "logical_cpus": int64(4), "memory_total_bytes": int64(16) << 30,
		"ac_online": true, "profile": "balanced", "governor": "powersave",
		"epp": "balance_performance", "swap_pages": map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
	}
	ovPlan, err := config.CompileSinglePlan(cfg, bnd, "")
	if err != nil {
		t.Fatalf("CompileSinglePlan(ov): %v", err)
	}

	mkTrial := func(parent, rid string, t0, dur int64, coll string, smp bool) (string, int64) {
		j := openFixtureJournal(t, parent, ovPlan, 0, cfg, bnd, rid, "single")
		ep := cfg["endpoint"].(map[string]any)
		_ = j.Observe("environment", "start", "", cloneMapJSON(t, envDoc))
		_ = j.Observe("environment", "end", "", cloneMapJSON(t, envDoc))
		_ = j.Observe("service_properties", "post_idle", "", map[string]any{"build_info": evidence.PrismBuild, "total_slots": int64(1)})
		_ = j.Observe("identity", "post_probe", "", map[string]any{"verification": "verified", "runtime_library_hashes": map[string]any{"lib": strings.Repeat("a", 64)}})
		_ = j.Observe("collector", "prepare", "", map[string]any{
			"schema_version": int64(evidence.SchemaVersion), "collector": coll,
			"sensors": map[string]any{"sources": []any{}}, "interval_ms": int64(100),
		})
		rq := rid + ":formal:1"
		ans := c0["reference_answer"].(string)
		s, e := t0, t0+dur
		t1 := s + 2_000_000
		body := map[string]any{
			"model": cfg["model"].(map[string]any)["display_name"],
			"messages": []any{map[string]any{"role": "user", "content": c0["prompt"]}},
			"stream": true, "generation": cfg["generation"],
		}
		if err := j.PrepareRequest(map[string]any{"request_id": rq, "phase": "formal", "ordinal": int64(1), "body": body}); err != nil {
			t.Fatal(err)
		}
		for _, ev := range []map[string]any{
			{"event_type": "request_started", "phase": "formal", "request_id": rq, "monotonic_ns": s - 1, "data": map[string]any{"case_id": c0["case_id"], "plan_index": int64(0), "attempt": int64(1), "body": body}},
			{"event_type": "content", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{"text": ans}},
			{"event_type": "usage", "phase": "formal", "request_id": rq, "monotonic_ns": e - 200_000, "data": map[string]any{"completion_tokens": int64(20), "prompt_tokens": int64(30), "source": "endpoint.usage", "scope": "completion_tokens"}},
			{"event_type": "finish", "phase": "formal", "request_id": rq, "monotonic_ns": e - 100_000, "data": map[string]any{"raw_finish_reason": "stop"}},
			{"event_type": "protocol_end", "phase": "formal", "request_id": rq, "monotonic_ns": e, "data": map[string]any{}},
			{"event_type": "request_finished", "phase": "formal", "request_id": rq, "monotonic_ns": e, "data": map[string]any{
				"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
				"error_category": nil, "protocol_complete": true, "t_send_ns": s,
				"t_first_content_ns": t1, "t_first_answer_ns": t1, "t_terminal_ns": e,
				"content": ans, "reasoning": "", "completion_tokens": int64(20),
				"token_source": "endpoint.usage", "token_scope": "completion_tokens",
			}},
		} {
			if err := j.AppendEvent(ev); err != nil {
				t.Fatalf("AppendEvent(%v): %v", ev["event_type"], err)
			}
		}
		if smp {
			_ = j.AppendMemory(map[string]any{
				"phase": "formal", "request_id": rq, "metric_name": "service_rss",
				"value": int64(512) << 20, "unit": "bytes", "source": "fx",
				"read_started_ns": s + 500_000, "read_finished_ns": s + 600_000,
				"server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil,
			})
		}
		_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": e + 10_000_000, "data": map[string]any{"reason": "plan_finished"}})
		if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
			t.Fatal(err)
		}
		_ = j.Close()
		return j.Dir(), e + 20_000_000
	}

	mkOv := func(out string, tol float64, onDur, cur int64) (string, int64) {
		if err := os.MkdirAll(out, 0o755); err != nil {
			t.Fatal(err)
		}
		pr, err := reporting.FreezeOverheadProtocol(reporting.FreezeOverheadProtocolOptions{
			CaseIDs: []string{c0["case_id"].(string)}, IntervalMS: 100,
			ToleranceRatio: tol, MaxWallSeconds: 60.0,
			ConfigSHA256:     evidence.SHA256Bytes(mustCanonicalBytes(t, cfg)),
			BundleSHA256:     evidence.SHA256Bytes(mustCanonicalBytes(t, bnd)),
			ToolSourceSHA256: strings.Repeat("2", 64),
		})
		if err != nil {
			t.Fatalf("FreezeOverheadProtocol: %v", err)
		}
		mustWriteCanonicalJSON(t, filepath.Join(out, "protocol.json"), pr)
		var ts []map[string]any
		for i, m := range reporting.OverheadOrder {
			on := m == "on"
			dur, coll := int64(50_000_000), "resource_off"
			if on {
				dur, coll = onDur, "linux-resource.v2"
			}
			var ad string
			ad, cur = mkTrial(filepath.Join(out, fmt.Sprintf("%02d-%s", i+1, m)), fmt.Sprintf("%s-%d", filepath.Base(out), i+1), cur, dur, coll, on)
			td, err := analysis.ReadTrial(ad, analysis.ReadTrialOptions{})
			if err != nil {
				t.Fatalf("ReadTrial(%s): %v", ad, err)
			}
			rel, _ := filepath.Rel(out, ad)
			manRaw, err := os.ReadFile(filepath.Join(ad, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			reqs := make([]any, len(td.Requests))
			for jIdx, r := range td.Requests {
				reqs[jIdx] = reporting.OverheadRequestProjection(r, false, false, false)
			}
			ts = append(ts, map[string]any{
				"mode": m, "protocol_sha256": pr["protocol_sha256"],
				"run_id": td.Run["run_id"], "completed": true,
				"path": filepath.ToSlash(rel), "manifest_sha256": evidence.SHA256Bytes(manRaw),
				"requests": reqs,
			})
		}
		mustWriteCanonicalJSON(t, filepath.Join(out, "trials.json"), ts)
		res, err := reporting.AssessOverhead(pr, ts)
		if err != nil {
			t.Fatalf("AssessOverhead: %v", err)
		}
		res["execution_exit_code"] = int64(0)
		res["elapsed_seconds"] = 1.0
		res["performance_comparison_eligible"] = false
		mustWriteCanonicalJSON(t, filepath.Join(out, "result.json"), res)
		return out, cur
	}

	ovOK, cur := mkOv(filepath.Join(base, "ov_ok"), 0.2, 51_000_000, 10_000_000_000)
	ovFail, cur := mkOv(filepath.Join(base, "ov_fail"), 0.01, 65_000_000, cur)
	ovT, _ := mkTrial(filepath.Join(base, "ov_t"), "ov-t", cur, 50_000_000, "linux-resource.v2", true)

	// Engine comparison v2 fixture (reusing w4bWriteCompareConfig).
	ep := filepath.Join(base, "ev2")
	modelDir := filepath.Join(ep, "m")
	_ = os.MkdirAll(modelDir, 0o755)
	_ = os.WriteFile(filepath.Join(modelDir, "config.json"), []byte("{}"), 0o600)
	tplPath := filepath.Join(modelDir, "t.jinja")
	_ = os.WriteFile(tplPath, []byte("{{messages}}"), 0o600)
	rawSmoke, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatal(err)
	}
	parsedSmoke, _ := canonicaljson.ParseStrict(rawSmoke)
	eb := parsedSmoke.(map[string]any)
	eb["cases"] = []any{eb["cases"].([]any)[0]}
	ebp := filepath.Join(ep, "b.json")
	mustWriteCanonicalJSON(t, ebp, eb)
	lCfg := w4bWriteCompareConfig(t, ep, "mlx-lm", modelDir, tplPath, evidence.SHA256Bytes([]byte("{{messages}}")), ebp, eb["version"].(string))
	rCfg := w4bWriteCompareConfig(t, ep, "omlx", modelDir, tplPath, evidence.SHA256Bytes([]byte("{{messages}}")), ebp, eb["version"].(string))
	ePD := filepath.Join(ep, "plan")
	ePl, err := config.FreezeComparisonPlan(config.ComparisonPlanOptions{
		LeftConfigs: []string{lCfg}, RightConfigs: []string{rCfg}, Bundles: []string{ebp},
		ExperimentID: "exp-e", HasExperimentID: true, Destination: ePD,
	})
	if err != nil {
		t.Fatalf("FreezeComparisonPlan: %v", err)
	}
	eB := filepath.Join(ep, "batch")
	_ = os.MkdirAll(filepath.Join(eB, "runs"), 0o755)
	mustWriteCanonicalJSON(t, filepath.Join(eB, "batch.json"), map[string]any{
		"schema_version": int64(evidence.SchemaVersion), "plan_sha256": ePl["plan_sha256"],
		"diagnostic": false, "tool_source_sha256": strings.Repeat("9", 64),
	})

	out := map[string]string{
		"base": base, "ev2_p": filepath.Join(ePD, "plan.json"), "ev2_b": eB, "ev2_d": ep,
		"ov": ovOK, "ov_f": ovFail, "ov_t": ovT,
	}
	for k, v := range buildEngineFitAndExtFixtures(t, base) {
		out[k] = v
	}
	out["rep_batch"] = buildSpeedVerifyFixtures(t, root)["complete"]
	pubFX := buildPublicCLIFixtures(t, root)
	pubPkg := filepath.Join(base, "pub_pkg")
	if code, _, stderr := runCLI(t, root, env, goBin, "public", "package", "--run", pubFX["sealed_run"], "--out", pubPkg); code != 0 {
		t.Fatalf("public package setup (%d): %s", code, stderr)
	}
	out["pub_run"], out["pub_ok"], out["pub_bad"], out["pub_pkg"] = pubFX["sealed_run"], pubFX["matching_config"], pubFX["mismatch_config"], pubPkg
	return out
}

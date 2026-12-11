package reporting

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/bundles"
	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	"inferyard/internal/scoring"
)

type publicFixtureSet struct {
	PrimaryRun      string
	OtherRun        string
	UnsealedRun     string
	LocalEngineRun  string
	MatchingConfig  string
	RelocatedConfig string
	MismatchConfig  string
}

func publicSyntheticEnv() map[string]any {
	return map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
		"os_release": map[string]any{"ID": "fixture", "VERSION_ID": "1"},
		"cpu_flags":  []any{"fixture_flag"}, "scaling_driver": "fixture_driver",
		"cpu_model":  "Fixture CPU 12-Core", "logical_cpus": int64(12),
		"memory_total_bytes": int64(40) << 30, "ac_online": true, "profile": "balanced",
		"governor": "powersave", "epp": "SECRET-custom-epp",
		"swap_pages": map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
	}
}

func generatePublicFixtures(t *testing.T) publicFixtureSet {
	t.Helper()
	base, err := evidence.ResolvePath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	coreRaw, err := bundles.BundleBytes("zh-core")
	if err != nil {
		t.Fatal(err)
	}
	core, err := bundles.ValidateBundleBytes(coreRaw)
	if err != nil {
		t.Fatal(err)
	}
	var inst17, qaCase, extCase map[string]any
	for _, rc := range core["cases"].([]any) {
		c := rc.(map[string]any)
		if asString(c["case_id"]) == "instruction-17" && inst17 == nil {
			inst17 = cloneAnyTest(c).(map[string]any)
		}
		if asString(c["category"]) == "qa" && qaCase == nil {
			qaCase = cloneAnyTest(c).(map[string]any)
		}
		if asString(c["category"]) == "extraction" && extCase == nil {
			extCase = cloneAnyTest(c).(map[string]any)
		}
	}
	cases := []any{inst17, qaCase, extCase}
	bundleDoc := cloneAnyTest(core).(map[string]any)
	bundleDoc["schema_version"] = evidence.SchemaVersion
	bundleDoc["cases"] = cases
	delete(bundleDoc, "review_records")
	cHash, err := bundles.ContentHash(bundleDoc)
	if err != nil {
		t.Fatal(err)
	}
	bundleDoc["review_records"] = []any{
		map[string]any{"reviewer": "fixture", "reviewed_at": "2026-12-08", "content_sha256": cHash, "conclusion": "approved"},
	}
	bundlePath := filepath.Join(base, "fixture-bundle.json")
	writeCanonicalFile(t, bundlePath, bundleDoc)

	ma := filepath.Join(base, "model-a.gguf")
	ta := filepath.Join(base, "tmpl-a.jinja")
	_ = os.WriteFile(ma, []byte("gguf-a"), 0o600)
	_ = os.WriteFile(ta, []byte("{{ messages }}"), 0o600)
	mb := filepath.Join(base, "relocated", "model-b.gguf")
	tb := filepath.Join(base, "relocated", "tmpl-b.jinja")
	_ = os.MkdirAll(filepath.Dir(mb), 0o755)
	_ = os.WriteFile(mb, []byte("gguf-b"), 0o600)
	_ = os.WriteFile(tb, []byte("{{ messages }}"), 0o600)

	makeCfg := func(root, model, tmpl, host, port, name string) map[string]any {
		cfg, _ := loadValidReportingConfig(t, bundlePath, asString(bundleDoc["version"]))
		cfg["schema_version"] = evidence.SchemaVersion
		m := asMap(cfg["model"])
		m["display_name"] = name
		m["local_path"] = model
		m["template_path"] = tmpl
		asMap(cfg["engine"])["startup_args"] = []any{
			"-m", model, "--chat-template-file", tmpl, "--host", host, "--port", port, "--ctx-size", "4096",
		}
		asMap(cfg["bundle"])["path"] = bundlePath
		asMap(cfg["bundle"])["version"] = bundleDoc["version"]
		asMap(cfg["generation"])["seed_support"] = "supported"
		cond := asMap(cfg["conditions"])
		cond["cache_policy"] = "disabled"
		cond["model_loaded"] = true
		cond["epp"] = "SECRET-custom-epp"
		cond["background_load"] = "SECRET-background"
		asMap(cfg["output"])["root"] = root
		return cfg
	}

	buildPrismRun := func(root, runID string, cfg map[string]any, seal bool, repeats int64, sections bool) string {
		cfgDig, _ := canonicaljson.Digest(cfg, true)
		bndDig, _ := canonicaljson.Digest(bundleDoc, true)
		caseIDs := make([]any, len(cases))
		for i, rc := range cases {
			caseIDs[i] = rc.(map[string]any)["case_id"]
		}
		exp := map[string]any{
			"schema_version": evidence.SchemaVersion, "experiment_id": runID + "-exp",
			"name":                "Public parity experiment",
			"definition_versions": map[string]any{"measurement": "phase2.v1", "scoring": scoring.ScorerVersion, "comparison": "phase2.v1"},
			"execution":           map[string]any{"concurrency": int64(1), "automatic_retries": int64(0), "order": "fixed", "seed": nil, "service_transition": "operator_verified"},
			"comparison":          map[string]any{"mode": "side-by-side", "factor": nil},
			"budget":              map[string]any{"max_requests": int64(len(cases)) * repeats, "max_wall_seconds": int64(3600), "min_disk_bytes": int64(1) << 30, "min_available_memory_bytes": int64(1) << 30},
			"workloads": []any{map[string]any{
				"workload_id": "quality-main", "purpose": "quality",
				"config": map[string]any{"path": "config.json", "sha256": cfgDig},
				"bundle": map[string]any{"path": "bundle.json", "sha256": bndDig},
				"protocol": map[string]any{"kind": "fixed", "case_ids": caseIDs},
				"repeats": repeats, "timeout_seconds": int64(180), "overhead_budget_seconds": int64(30),
				"input_target_tokens": nil, "output_budget_tokens": int64(512),
			}},
		}
		if sections {
			exp["performance_environment"] = map[string]any{"max_external_cpu_percent": int64(10), "max_external_interval_seconds": int64(1)}
			exp["goodput_thresholds"] = map[string]any{"quality_state": "pass", "e2e_latency_ms_max": int64(5000)}
			exp["safety"] = map[string]any{"interval_seconds": int64(5), "max_external_cpu_percent": int64(80), "check_environment": true}
		}
		plan, err := config.CompilePlan(exp)
		if err != nil {
			t.Fatalf("CompilePlan(%s): %v", runID, err)
		}
		tid := asString(asMapSlice(plan["trials"])[0]["trial_id"])
		cfgBytes, _ := canonicaljson.MarshalCompact(cfg)
		j, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
			OutputRoot: root, RunID: runID,
			RunMeta: map[string]any{
				"kind": "run", "execution_mode": "experiment", "origin": "measured",
				"schema_version": evidence.SchemaVersion, "run_id": runID,
				"experiment_id": exp["experiment_id"], "trial_id": tid, "plan_sha256": plan["plan_sha256"],
				"parent_run_id": nil, "relation": "initial", "tool_version": "0.1.0-test",
				"tool_source_sha256": strings.Repeat("c", 64), "definition_versions": exp["definition_versions"],
				"resumed_case_ids": []any{}, "diagnostic": false,
			},
			Plan: plan,
			Selection: map[string]any{
				"schema_version": evidence.SchemaVersion, "run_id": runID, "trial_id": tid,
				"case_ids": caseIDs, "scorer_sha256": scoring.ScorerHash(scoring.ScorerVersion),
				"parent_events_sha256": nil,
			},
			Config: cfg, Bundle: bundleDoc, ConfigSourceBytes: cfgBytes, ConfigSourceMediaType: "application/json",
		})
		if err != nil {
			t.Fatalf("OpenTrialJournal(%s): %v", runID, err)
		}
		defer func() { _ = j.Close() }()

		_ = j.Observe("environment", "start", "", publicSyntheticEnv())
		_ = j.Observe("environment", "end", "", publicSyntheticEnv())
		_ = j.Observe("service_properties", "post_idle", "", map[string]any{"build_info": evidence.PrismBuild, "total_slots": int64(1)})
		_ = j.Observe("identity", "post_probe", "", map[string]any{"verification": "verified", "source": "parity_fixture"})

		var cursor int64 = 1_000_000_000
		ep := asMap(cfg["endpoint"])
		policy := asMap(bundleDoc["answer_policy"])
		for idx, rc := range cases {
			cm := rc.(map[string]any)
			cid := asString(cm["case_id"])
			rid := fmt.Sprintf("%s:formal:%d", runID, idx+1)
			body := map[string]any{"model": asMap(cfg["model"])["display_name"], "messages": []any{map[string]any{"role": "user", "content": cm["prompt"]}}, "stream": true, "generation": cfg["generation"]}
			_ = j.PrepareRequest(map[string]any{"request_id": rid, "phase": "formal", "ordinal": idx + 1, "body": body})
			start, end := cursor, cursor+int64(idx+1)*40_000_000
			cursor = end + 100_000_000
			ans := asString(cm["reference_answer"])
			runes := []rune(ans)
			mid := len(runes) / 2
			part1, part2 := string(runes[:mid]), string(runes[mid:])
			timings := timing.CaptureTimings(map[string]any{"cache_n": 0, "prompt_n": 24 + idx, "predicted_n": 12 + idx, "prompt_ms": 10.0 + float64(idx), "predicted_ms": 30.0 + float64(idx)*4.0}, true)
			caseRaw, _ := canonicaljson.MarshalCompact(cm)
			scRes, _ := scoring.ScoreCaseBytes(caseRaw, ans, policy, scoring.ScorerVersion, "stop")
			for _, ev := range []map[string]any{
				{"event_type": "request_started", "phase": "formal", "request_id": rid, "monotonic_ns": start - 1, "data": map[string]any{"case_id": cid, "plan_index": idx, "attempt": 1, "body": body}},
				{"event_type": "arrival_capture", "phase": "formal", "request_id": rid, "monotonic_ns": start, "data": map[string]any{"streaming": true, "source": "decoded_delta"}},
				{"event_type": "http_response", "phase": "formal", "request_id": rid, "monotonic_ns": start + 1_000_000, "data": map[string]any{"status_code": 200}},
				{"event_type": "block_arrived", "phase": "formal", "request_id": rid, "monotonic_ns": start + 2_000_000, "data": map[string]any{"index": 1, "channel": "content"}},
				{"event_type": "content", "phase": "formal", "request_id": rid, "monotonic_ns": start + 2_000_000, "data": map[string]any{"text": part1}},
				{"event_type": "block_arrived", "phase": "formal", "request_id": rid, "monotonic_ns": start + 12_000_000, "data": map[string]any{"index": 2, "channel": "content"}},
				{"event_type": "content", "phase": "formal", "request_id": rid, "monotonic_ns": start + 12_000_000, "data": map[string]any{"text": part2}},
				{"event_type": "usage", "phase": "formal", "request_id": rid, "monotonic_ns": end - 3_000_000, "data": map[string]any{"completion_tokens": 12 + idx, "prompt_tokens": 24 + idx, "source": "endpoint.usage", "scope": "completion_tokens"}},
				{"event_type": "finish", "phase": "formal", "request_id": rid, "monotonic_ns": end - 2_000_000, "data": map[string]any{"raw_finish_reason": "stop"}},
				{"event_type": "engine_timings", "phase": "formal", "request_id": rid, "monotonic_ns": end - 1_000_000, "data": timings},
				{"event_type": "protocol_end", "phase": "formal", "request_id": rid, "monotonic_ns": end, "data": map[string]any{}},
				{"event_type": "request_finished", "phase": "formal", "request_id": rid, "monotonic_ns": end, "data": map[string]any{
					"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
					"error_category": nil, "protocol_complete": true,
					"t_send_ns": start, "t_first_content_ns": start + 2_000_000, "t_first_answer_ns": start + 2_000_000,
					"t_terminal_ns": end, "content": ans, "reasoning": "",
					"completion_tokens": 12 + idx, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
				}},
				{"event_type": "score", "phase": "scoring", "request_id": rid, "monotonic_ns": end + 1_000_000, "data": scRes},
				{"event_type": "idle_observed", "phase": "formal", "request_id": rid, "monotonic_ns": end + 2_000_000, "data": map[string]any{"state": "idle", "source": "/slots:is_processing"}},
			} {
				_ = j.AppendEvent(ev)
			}
			_ = j.AppendMemory(map[string]any{"phase": "formal", "request_id": rid, "metric_name": "system_mem_available", "value": (int64(8) << 30) - int64(idx)*(1<<20), "unit": "bytes", "source": "parity_fixture", "read_started_ns": start + 5_000_000, "read_finished_ns": start + 6_000_000, "server_pid": nil, "process_start_ticks": nil, "missing_reason": nil})
			_ = j.AppendMemory(map[string]any{"phase": "formal", "request_id": rid, "metric_name": "service_rss", "value": (int64(6) << 30) + int64(idx)*2*(1<<20), "unit": "bytes", "source": "parity_fixture", "read_started_ns": start + 7_000_000, "read_finished_ns": start + 8_000_000, "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil})
		}
		_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": cursor + 100_000_000, "data": map[string]any{"reason": "plan_finished"}})
		if seal {
			if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
				t.Fatalf("Seal(%s): %v", runID, err)
			}
		}
		return j.Dir()
	}

	pcfg := makeCfg(filepath.Join(base, "run-primary-root"), ma, ta, "127.0.0.1", "8080", "public-parity-model")
	prun := buildPrismRun(filepath.Join(base, "run-primary-root"), "public-primary", pcfg, true, 2, true)
	urun := buildPrismRun(filepath.Join(base, "run-unsealed-root"), "public-unsealed", pcfg, false, 1, false)
	ocfg := makeCfg(filepath.Join(base, "run-other-root"), ma, ta, "127.0.0.1", "8080", "other-model")
	asMap(ocfg["conditions"])["threads"] = int64(8)
	orun := buildPrismRun(filepath.Join(base, "run-other-root"), "public-other", ocfg, true, 1, false)
	lrun := buildPublicLocalRun(t, base, filepath.Join(base, "run-local-root"), bundlePath, bundleDoc)

	writeTOML := func(name string, cfg map[string]any) string {
		s, err := config.RenderTOML(cfg)
		if err != nil {
			t.Fatalf("RenderTOML(%s): %v", name, err)
		}
		p := filepath.Join(base, name)
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mpath := writeTOML("matching-config.toml", pcfg)
	rcfg := makeCfg(filepath.Join(base, "relocated-out"), mb, tb, "::1", "18080", "public-parity-model")
	asMap(rcfg["engine"])["startup_args"] = []any{"--model=" + mb, "--chat-template-file=" + tb, "--host=::1", "--port=18080", "--ctx-size", "4096"}
	rpath := writeTOML("relocated-config.toml", rcfg)
	xcfg := cloneAnyTest(pcfg).(map[string]any)
	asMap(xcfg["conditions"])["threads"] = asMap(xcfg["conditions"])["threads"].(int64) + 1
	asMap(xcfg["conditions"])["epp"] = "different-epp"
	xpath := writeTOML("mismatch-config.toml", xcfg)

	return publicFixtureSet{
		PrimaryRun: prun, OtherRun: orun, UnsealedRun: urun, LocalEngineRun: lrun,
		MatchingConfig: mpath, RelocatedConfig: rpath, MismatchConfig: xpath,
	}
}

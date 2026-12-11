package community

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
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

func deepCloneMap(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	raw, err := canonicaljson.MarshalCompact(m)
	if err != nil {
		t.Fatal(err)
	}
	v, err := canonicaljson.ParseStrict(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(map[string]any)
}

func buildLayout2RunForSubmit(t *testing.T, outRoot, cfgToml, runID string, includeL07 bool) string {
	t.Helper()
	smokeBytes, err := bundles.BundleBytes("zh-smoke")
	if err != nil {
		t.Fatalf("BundleBytes(zh-smoke): %v", err)
	}
	bundleDoc, err := bundles.ValidateBundleBytes(smokeBytes)
	if err != nil {
		t.Fatalf("ValidateBundleBytes: %v", err)
	}
	bundlePath := filepath.Join(outRoot, runID+"-bundle.json")
	if err := os.WriteFile(bundlePath, smokeBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	tomlRaw, err := os.ReadFile(cfgToml)
	if err != nil {
		t.Fatal(err)
	}
	tomlText := strings.ReplaceAll(string(tomlRaw), "../contracts/bundle.valid.json", filepath.ToSlash(bundlePath))
	tomlText = strings.ReplaceAll(tomlText, `version = "fixture-v1"`, fmt.Sprintf(`version = %q`, bundleDoc["version"]))
	localToml := filepath.Join(outRoot, runID+"-config.toml")
	if err := os.WriteFile(localToml, []byte(tomlText), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.LoadConfigWithBundle(localToml)
	if err != nil {
		t.Fatalf("LoadConfigWithBundle: %v", err)
	}
	cfg := deepCloneMap(t, loaded.Config)
	cfg["schema_version"] = evidence.SchemaVersion
	cfg["model"].(map[string]any)["display_name"] = "SmolLM2 135M Instruct"
	cfg["model"].(map[string]any)["local_path"] = "/Users/alice/models/SmolLM2-135M-Instruct-Q4_K_M.gguf"
	cfg["generation"].(map[string]any)["seed_support"] = "supported"
	cond := cfg["conditions"].(map[string]any)
	cond["cache_policy"] = "disabled"
	cond["model_loaded"] = true
	cfg["output"].(map[string]any)["root"] = outRoot

	bundle := deepCloneMap(t, loaded.Bundle)
	bundle["schema_version"] = evidence.SchemaVersion
	bundle["bundle_id"] = "zh-core-v3"
	bundle["version"] = "3.1.0"
	seedCase := bundle["cases"].([]any)[0].(map[string]any)
	cases := make([]any, 13)
	caseIDs := make([]any, 13)
	for i := range 13 {
		c := deepCloneMap(t, seedCase)
		cid := fmt.Sprintf("case-%d", i)
		c["case_id"] = cid
		cases[i] = c
		caseIDs[i] = cid
	}
	bundle["cases"] = cases
	cfg["bundle"].(map[string]any)["version"] = "3.1.0"

	expID := "exp-" + runID
	plan, err := config.CompileSinglePlan(cfg, bundle, expID)
	if err != nil {
		t.Fatalf("CompileSinglePlan: %v", err)
	}
	trialID := plan["trials"].([]any)[0].(map[string]any)["trial_id"].(string)

	var mono int64 = 1_000_000_000
	journal, err := evidence.OpenTrialJournal(evidence.TrialJournalOptions{
		OutputRoot: outRoot,
		RunID:      runID,
		RunMeta: map[string]any{
			"schema_version": evidence.SchemaVersion,
			"run_id":         runID,
			"experiment_id":  expID,
			"trial_id":       trialID,
			"kind":           "run",
			"execution_mode": "single",
			"definition_versions": map[string]any{
				"scoring": scoring.ScorerVersion,
			},
		},
		Selection: map[string]any{
			"schema_version": evidence.SchemaVersion,
			"run_id":         runID,
			"experiment_id":  expID,
			"trial_id":       trialID,
			"case_ids":       caseIDs,
			"bundle":         "zh-core-v3",
			"bundle_version": "3.1.0",
			"scorer_version": scoring.ScorerVersion,
		},
		Plan:        plan,
		Config:      cfg,
		Bundle:      bundle,
		MonotonicNS: func() int64 { mono += 10; return mono },
	})
	if err != nil {
		t.Fatalf("OpenTrialJournal(%s): %v", runID, err)
	}
	defer func() { _ = journal.Close() }()
	runDir := journal.Dir()

	envDoc := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
		"os_release": map[string]any{"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": []any{"avx2"},
		"scaling_driver": "fixture", "cpu_model": "Apple M4 Max", "logical_cpus": 16,
		"memory_total_bytes": int64(64) << 30, "ac_online": true, "profile": "balanced",
		"governor": "powersave", "epp": "balance_performance",
		"swap_pages": map[string]any{"pswpin": 0, "pswpout": 0},
	}
	for _, stage := range []string{"start", "end"} {
		if err := journal.Observe("environment", stage, "", deepCloneMap(t, envDoc)); err != nil {
			t.Fatalf("Observe environment %s: %v", stage, err)
		}
	}
	genCfg := cfg["generation"].(map[string]any)
	params := map[string]any{}
	for _, k := range []string{"seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens"} {
		params[k] = map[string]any{"requested": genCfg[k], "effective": genCfg[k], "verification": "verified", "source": "fixture"}
	}
	if err := journal.Observe("identity", "post_probe", "", map[string]any{
		"verification":          "verified",
		"source":                "fixture",
		"runtime_library_hashes": map[string]any{"a.so": strings.Repeat("a", 64)},
		"effective_parameters":  map[string]any{"parameters": params},
	}); err != nil {
		t.Fatalf("Observe identity: %v", err)
	}

	ep := cfg["endpoint"].(map[string]any)
	ansPolicy := bundle["answer_policy"].(map[string]any)
	var cursor int64 = 1_000_000_000
	for idx, rawCase := range cases {
		c := rawCase.(map[string]any)
		key := fmt.Sprintf("req-%d", idx)
		start, end := cursor, cursor+1_000_000_000
		cursor = end + 1_000_000_000
		body := map[string]any{
			"model":      cfg["model"].(map[string]any)["display_name"],
			"messages":   []any{map[string]any{"role": "user", "content": c["prompt"]}},
			"stream":     true,
			"generation": genCfg,
		}
		if err := journal.PrepareRequest(map[string]any{"request_id": key, "phase": "formal", "ordinal": idx + 1, "body": body}); err != nil {
			t.Fatalf("PrepareRequest(%s): %v", key, err)
		}
		ev := func(evType, phase string, reqID any, data map[string]any, ns int64) {
			if err := journal.AppendEvent(map[string]any{
				"event_type": evType, "phase": phase, "request_id": reqID, "data": data, "monotonic_ns": ns,
			}); err != nil {
				t.Fatalf("AppendEvent(%s/%s): %v", key, evType, err)
			}
		}
		ev("request_started", "formal", key, map[string]any{"case_id": c["case_id"], "plan_index": idx, "attempt": 1, "body": body}, start-1)
		if includeL07 {
			ev("arrival_capture", "formal", key, map[string]any{"streaming": true, "source": "decoded_delta"}, start)
		}
		answer := "wrong-answer"
		if idx < 7 {
			answer = c["reference_answer"].(string)
		}
		if includeL07 {
			ev("block_arrived", "formal", key, map[string]any{"index": 1, "channel": "content"}, start+1)
		}
		ev("content", "formal", key, map[string]any{"text": answer}, start+1)
		ev("usage", "formal", key, map[string]any{"completion_tokens": 20, "prompt_tokens": 10, "source": "endpoint.usage", "scope": "completion_tokens"}, start+2)
		ev("finish", "formal", key, map[string]any{"raw_finish_reason": "stop"}, end-2)
		if includeL07 {
			tim := timing.CaptureTimings(map[string]any{
				"cache_n": 0, "prompt_n": 10, "predicted_n": 21, "prompt_ms": 50.0, "predicted_ms": 250.0 + float64(idx)*10.0,
			}, true, timing.ServerDefinition)
			ev("engine_timings", "formal", key, tim, end-1)
		}
		ev("protocol_end", "formal", key, map[string]any{}, end)
		ev("request_finished", "formal", key, map[string]any{
			"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
			"error_category": nil, "protocol_complete": true,
			"t_send_ns": start, "t_first_content_ns": start + 1, "t_first_answer_ns": start + 1, "t_terminal_ns": end,
			"content": answer, "reasoning": "", "completion_tokens": 20,
			"token_source": "endpoint.usage", "token_scope": "completion_tokens",
		}, end)
		caseBytes, err := json.Marshal(c)
		if err != nil {
			t.Fatalf("marshal case: %v", err)
		}
		scored, err := scoring.ScoreCaseBytes(caseBytes, answer, ansPolicy, scoring.ScorerVersion, "stop")
		if err != nil {
			t.Fatalf("ScoreCaseBytes: %v", err)
		}
		ev("score", "scoring", key, scored, end+1)
		if err := journal.AppendMemory(map[string]any{
			"phase": "formal", "request_id": key, "metric_name": "service_rss", "value": int64(5+(idx%3)) << 30,
			"unit": "bytes", "source": "fixture", "read_started_ns": start + 10, "read_finished_ns": start + 11,
			"server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": nil,
		}); err != nil {
			t.Fatalf("AppendMemory: %v", err)
		}
	}
	if err := journal.AppendEvent(map[string]any{
		"event_type": "run_stopped", "phase": "finalizing", "request_id": nil,
		"data": map[string]any{"reason": "plan_finished"}, "monotonic_ns": cursor + 1_000_000_000,
	}); err != nil {
		t.Fatalf("run_stopped: %v", err)
	}
	if _, err := journal.Seal(evidence.TrialSealOptions{}); err != nil {
		t.Fatalf("Seal(%s): %v", runID, err)
	}
	return runDir
}

func TestSubmitDryRunInputsAndEventsFallback(t *testing.T) {
	root := repoRootForTest(t)
	tmp := t.TempDir()
	cacheDir := filepath.Join(tmp, "empty-cache")
	t.Setenv("INFERYARD_CATALOG_CACHE_DIR", cacheDir)

	cfgToml := filepath.Join(root, "internal", "config", "testdata", "valid.toml")
	runL07 := buildLayout2RunForSubmit(t, tmp, cfgToml, "run-l07", true)
	runN04 := buildLayout2RunForSubmit(t, tmp, cfgToml, "run-n04", false)

	resL07, err := SubmitRunDir(context.Background(), runL07, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir(run-l07): %v", err)
	}
	if resL07.Submission.SpeedMetric != "decode_tps" {
		t.Fatalf("run-l07 speed_metric = %q, want decode_tps", resL07.Submission.SpeedMetric)
	}
	if resL07.Submission.PassRate == nil || math.Abs(*resL07.Submission.PassRate-0.538462) > 1e-6 {
		t.Fatalf("run-l07 pass_rate = %v, want 0.538462", resL07.Submission.PassRate)
	}
	if resL07.Submission.PeakMemBytes == nil || *resL07.Submission.PeakMemBytes != int64(7)<<30 {
		t.Fatalf("run-l07 peak_mem_bytes = %v, want %d", resL07.Submission.PeakMemBytes, int64(7)<<30)
	}
	if sub := resL07.Submission; sub.DecodeTPS == nil || *sub.DecodeTPS != *sub.SpeedTPS || sub.LatencyP50Ms == nil ||
		sub.LatencyP95Ms != nil || sub.PeakGPUMemBytes != nil || sub.ContextSize == nil || *sub.ContextSize != 4096 {
		t.Fatalf("run-l07 report metrics = %+v", sub)
	}

	resN04, err := SubmitRunDir(context.Background(), runN04, ProjectOptions{}, true, nil)
	if err != nil {
		t.Fatalf("SubmitRunDir(run-n04): %v", err)
	}
	if resN04.Submission.SpeedMetric != "output_tps" {
		t.Fatalf("run-n04 speed_metric = %q, want output_tps", resN04.Submission.SpeedMetric)
	}
	if resN04.Submission.SpeedTPS == nil || *resN04.Submission.SpeedTPS <= 0 {
		t.Fatalf("run-n04 speed_tps = %v, want > 0", resN04.Submission.SpeedTPS)
	}
}

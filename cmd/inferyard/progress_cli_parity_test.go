package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"inferyard/internal/config"
	"inferyard/internal/contracts/canonicaljson"
	"inferyard/internal/contracts/timing"
	"inferyard/internal/evidence"
	"inferyard/internal/reporting"
	"inferyard/internal/scoring"
)

func buildProgressFixtures(t *testing.T, root, goBin string, env []string) map[string]string {
	t.Helper()
	base := canonicalTempDir(t)
	initWS := func(path string, bundleNames ...string) {
		args := []string{"init", "--out", path}
		for _, b := range bundleNames {
			args = append(args, "--bundle", b)
		}
		if code, out, stderr := runCLI(t, root, env, goBin, args...); code != 0 {
			t.Fatalf("init %s failed (%d): %s\n%s", path, code, stderr, out)
		}
	}

	freshWS := filepath.Join(base, "fresh 'ws' 01")
	initWS(freshWS)

	extWS := filepath.Join(base, "ext-ws")
	extRes := filepath.Join(base, "ext-results")
	extRep := filepath.Join(base, "ext-reports")
	initWS(extWS, "zh-smoke")
	mustWriteCanonicalJSON(t, filepath.Join(extWS, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind": "device_preflight.v1", "hardware": map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})
	bp := filepath.Join(extWS, "bundles", "zh-smoke.json")
	cand := filepath.Join(extWS, "candidates", "zh-smoke-1", "candidate.toml")
	_ = os.MkdirAll(filepath.Dir(cand), 0o755)
	_ = os.WriteFile(cand, []byte("# candidate\n"), 0o600)
	mustWriteCanonicalJSON(t, filepath.Join(filepath.Dir(cand), "preparation.json"), map[string]any{
		"kind": "config_candidate.v1", "schema_version": int64(3), "bundle": bp, "candidate": cand,
	})
	cfgp := filepath.Join(extWS, "bound", "zh-smoke-1", "config.toml")
	_ = os.MkdirAll(filepath.Dir(cfgp), 0o755)
	_ = os.WriteFile(cfgp, []byte("# bound\n"), 0o600)
	mustWriteCanonicalJSON(t, filepath.Join(filepath.Dir(cfgp), "preparation.json"), map[string]any{
		"kind": "config_binding.v1", "schema_version": int64(3), "candidate": cand, "config": cfgp,
	})

	rawBnd, err := os.ReadFile(bp)
	if err != nil {
		t.Fatal(err)
	}
	scCtx := scoring.NewContext()
	bundle, err := scCtx.PrepareBundleBytes(rawBnd)
	if err != nil {
		t.Fatal(err)
	}
	lb := loadBaseFixtureConfig(t, root)
	cfg := cloneMapJSON(t, lb.Config)
	cfg["schema_version"] = int64(evidence.SchemaVersion)
	cfg["model"].(map[string]any)["display_name"] = "progress-cli-parity-model"
	cfg["generation"].(map[string]any)["seed_support"] = "supported"
	cfg["conditions"].(map[string]any)["cache_policy"] = "disabled"
	cfg["conditions"].(map[string]any)["model_loaded"] = true
	cfg["bundle"] = map[string]any{"path": bp, "version": bundle["version"]}
	cfg["output"].(map[string]any)["root"] = extRes

	plan, err := config.CompileSinglePlan(cfg, bundle, "")
	if err != nil {
		t.Fatalf("CompileSinglePlan: %v", err)
	}
	envDoc := map[string]any{
		"platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
		"os_release": map[string]any{"ID": "fixture", "VERSION_ID": "1"},
		"cpu_flags": []any{"fixture_flag"}, "scaling_driver": "fixture_driver",
		"cpu_model": "Fixture CPU 8-Core", "logical_cpus": int64(8),
		"memory_total_bytes": int64(32) << 30, "ac_online": true, "profile": "balanced",
		"governor": "powersave", "epp": "balance_performance",
		"swap_pages": map[string]any{"pswpin": int64(0), "pswpout": int64(0)},
	}
	rid := "20260101T000004Z-complete"
	j := openFixtureJournal(t, extRes, plan, 0, cfg, bundle, rid, "single")
	_ = j.Observe("environment", "start", "", cloneMapJSON(t, envDoc))
	_ = j.Observe("environment", "end", "", cloneMapJSON(t, envDoc))
	_ = j.Observe("service_properties", "post_idle", "", map[string]any{"build_info": evidence.PrismBuild, "total_slots": int64(1)})
	_ = j.Observe("identity", "post_probe", "", map[string]any{"verification": "verified", "source": "fixture"})

	var cur int64 = 1_000_000_000
	policy := bundle["answer_policy"].(map[string]any)
	for i, item := range bundle["cases"].([]any) {
		c := item.(map[string]any)
		rq := fmt.Sprintf("%s:formal:%d", rid, i+1)
		t0, t1 := cur, cur+20_000_000
		cur = t1 + 50_000_000
		ans, _ := c["reference_answer"].(string)
		if ans == "" {
			ans = "ok"
		}
		body := map[string]any{
			"model":      cfg["model"].(map[string]any)["display_name"],
			"messages":   []any{map[string]any{"role": "user", "content": c["prompt"]}},
			"stream":     true,
			"generation": cfg["generation"],
		}
		if err := j.PrepareRequest(map[string]any{"request_id": rq, "phase": "formal", "ordinal": int64(i + 1), "body": body}); err != nil {
			t.Fatal(err)
		}
		scoreRes, err := scCtx.Score(c["case_id"].(string), ans, policy, scoring.ScorerVersion, "stop")
		if err != nil {
			t.Fatal(err)
		}
		tm := timing.CaptureTimings(map[string]any{"cache_n": int64(0), "prompt_n": int64(18), "predicted_n": int64(12), "prompt_ms": 10.0, "predicted_ms": 20.0}, true)
		for _, ev := range []map[string]any{
			{"event_type": "request_started", "phase": "formal", "request_id": rq, "monotonic_ns": t0 - 1, "data": map[string]any{"case_id": c["case_id"], "plan_index": int64(i), "attempt": int64(1), "body": body}},
			{"event_type": "arrival_capture", "phase": "formal", "request_id": rq, "monotonic_ns": t0, "data": map[string]any{"streaming": true, "source": "decoded_delta"}},
			{"event_type": "http_response", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 1_000_000, "data": map[string]any{"status_code": int64(200)}},
			{"event_type": "block_arrived", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2_000_000, "data": map[string]any{"index": int64(1), "channel": "content"}},
			{"event_type": "content", "phase": "formal", "request_id": rq, "monotonic_ns": t0 + 2_000_000, "data": map[string]any{"text": ans}},
			{"event_type": "usage", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 3_000_000, "data": map[string]any{"completion_tokens": int64(12), "prompt_tokens": int64(18), "source": "endpoint.usage", "scope": "completion_tokens"}},
			{"event_type": "finish", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 2_000_000, "data": map[string]any{"raw_finish_reason": "stop"}},
			{"event_type": "engine_timings", "phase": "formal", "request_id": rq, "monotonic_ns": t1 - 1_000_000, "data": tm},
			{"event_type": "protocol_end", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{}},
			{"event_type": "request_finished", "phase": "formal", "request_id": rq, "monotonic_ns": t1, "data": map[string]any{
				"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": false,
				"error_category": nil, "protocol_complete": true, "t_send_ns": t0,
				"t_first_content_ns": t0 + 2_000_000, "t_first_answer_ns": t0 + 2_000_000, "t_terminal_ns": t1,
				"content": ans, "reasoning": "", "completion_tokens": int64(12),
				"token_source": "endpoint.usage", "token_scope": "completion_tokens",
			}},
			{"event_type": "score", "phase": "scoring", "request_id": rq, "monotonic_ns": t1 + 1_000_000, "data": scoreRes},
		} {
			if err := j.AppendEvent(ev); err != nil {
				t.Fatalf("AppendEvent(%v): %v", ev["event_type"], err)
			}
		}
	}
	_ = j.AppendMemory(map[string]any{
		"phase": "formal", "request_id": nil, "metric_name": "system_mem_available",
		"value": int64(8) << 30, "unit": "bytes", "source": "fixture",
		"read_started_ns": int64(1_000_000_010), "read_finished_ns": int64(1_000_000_011),
		"server_pid": nil, "process_start_ticks": nil, "missing_reason": nil,
	})
	_ = j.AppendEvent(map[string]any{"event_type": "run_stopped", "phase": "finalizing", "request_id": nil, "monotonic_ns": cur + 100_000_000, "data": map[string]any{"reason": "plan_finished"}})
	if _, err := j.Seal(evidence.TrialSealOptions{}); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()
	if _, err := reporting.WriteStudioReport([]string{filepath.Join(extRes, rid)}, filepath.Join(extRep, "summary-1")); err != nil {
		t.Fatalf("WriteStudioReport: %v", err)
	}

	uninit := filepath.Join(base, "uninitialized")
	_ = os.MkdirAll(uninit, 0o755)
	cprep := filepath.Join(base, "corrupt-prep")
	_ = os.MkdirAll(cprep, 0o755)
	_ = os.WriteFile(filepath.Join(cprep, "preparation.json"), []byte("{not json\n"), 0o600)
	crep := filepath.Join(base, "corrupt-report")
	initWS(crep, "zh-smoke")
	_ = os.MkdirAll(filepath.Join(crep, "reports", "summary-1"), 0o755)
	_ = os.WriteFile(filepath.Join(crep, "reports", "summary-1", "studio.json"), []byte("{broken\n"), 0o600)

	return map[string]string{
		"fresh_ws": freshWS, "ext_ws": extWS, "ext_results": extRes, "ext_reports": extRep,
		"missing_reports": filepath.Join(base, "no-reports-yet"),
		"missing_ws":      filepath.Join(base, "does-not-exist"),
		"uninit_ws":       uninit, "corrupt_prep": cprep, "corrupt_report": crep,
	}
}

func TestW1b2aProgressCLIBehaviorAndContracts(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "INFERYARD_NO_DAEMON=1")

	fx := buildProgressFixtures(t, root, goBin, env)

	t.Run("help_flags", func(t *testing.T) {
		for _, args := range [][]string{
			{"progress", "--help"},
			{"progress", "-h"},
			{"progress", "--workspace", "x", "--help"},
		} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
			if goCode != 0 || len(goOut) == 0 || len(goErr) != 0 {
				t.Fatalf("%v: code=%d outLen=%d stderr=%q", args, goCode, len(goOut), goErr)
			}
			for _, tok := range []string{"usage: inferyard progress", "-workspace", "-results", "-reports"} {
				if !strings.Contains(string(goOut), tok) {
					t.Errorf("%v usage missing %q: %s", args, tok, goOut)
				}
			}
		}
	})

	t.Run("invalid_arguments", func(t *testing.T) {
		for _, args := range [][]string{
			{"progress"},
			{"progress", "--workspace", "x", "extra"},
			{"progress", "--unknown"},
			{"progress", "--workspace", "x", "--", "--help"},
		} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
			if goCode != 2 || len(goErr) == 0 {
				t.Fatalf("%v code=%d stderr=%q, want 2 with stderr", args, goCode, goErr)
			}
			var gDoc map[string]any
			if err := json.Unmarshal(goOut, &gDoc); err != nil {
				t.Fatalf("%v go json: %v (%s)", args, err, goOut)
			}
			if gDoc["command"] != "progress" || gDoc["status"] != "blocked" || gDoc["completeness"] != "incomplete" || !strings.Contains(string(goOut), `"invalid_input"`) {
				t.Errorf("%v unexpected envelope: %s", args, goOut)
			}
			details, _ := gDoc["details"].(map[string]any)
			if reason, _ := details["reason"].(string); strings.TrimSpace(reason) == "" {
				t.Errorf("%v expected non-empty details.reason: %s", args, goOut)
			}
		}
	})

	assertSuccess := func(t *testing.T, label string, args ...string) map[string]any {
		t.Helper()
		goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
		if goCode != 0 || len(goErr) != 0 {
			t.Fatalf("%s code=%d stderr=%q out=%s", label, goCode, goErr, goOut)
		}
		if _, err := canonicaljson.ParseStrict(goOut); err != nil {
			t.Fatalf("%s invalid canonical JSON: %v", label, err)
		}
		var doc map[string]any
		if err := json.Unmarshal(goOut, &doc); err != nil {
			t.Fatalf("%s unmarshal go stdout: %v", label, err)
		}
		if doc["kind"] != "progress" {
			t.Errorf("%s expected kind=progress, got %v", label, doc["kind"])
		}
		if _, hasCmd := doc["command"]; hasCmd {
			t.Errorf("%s must emit raw details without CommandResult envelope: %s", label, goOut)
		}
		return doc
	}

	t.Run("valid_initialized_workspace", func(t *testing.T) {
		doc := assertSuccess(t, "fresh_ws", "progress", "--workspace", fx["fresh_ws"])
		if doc["next_action"] != "device_check" || doc["default_scope_complete"] != false {
			t.Errorf("unexpected fresh_ws state: next_action=%v complete=%v", doc["next_action"], doc["default_scope_complete"])
		}
		symWS := filepath.Join(t.TempDir(), "ws-link")
		if os.Symlink(fx["fresh_ws"], symWS) == nil {
			symDoc := assertSuccess(t, "symlink_ws", "progress", "--workspace", symWS)
			if symDoc["next_action"] != doc["next_action"] {
				t.Errorf("symlink_ws next_action=%v want %v", symDoc["next_action"], doc["next_action"])
			}
		}
	})

	t.Run("external_results_and_reports", func(t *testing.T) {
		resOnly := assertSuccess(t, "ext_results_only", "progress", "--workspace", fx["ext_ws"], "--results", fx["ext_results"])
		if resOnly["next_action"] != "report" || resOnly["default_scope_complete"] != false {
			t.Errorf("expected next_action=report with --results only, got %v / %v", resOnly["next_action"], resOnly["default_scope_complete"])
		}
		before := assertSuccess(t, "ext_results_missing_reports", "progress", "--workspace", fx["ext_ws"], "--results", fx["ext_results"], "--reports", fx["missing_reports"])
		if before["next_action"] != "report" || before["default_scope_complete"] != false {
			t.Errorf("expected next_action=report before report, got %v / %v", before["next_action"], before["default_scope_complete"])
		}
		after := assertSuccess(t, "ext_results_and_reports", "progress", "--workspace", fx["ext_ws"], "--results", fx["ext_results"], "--reports", fx["ext_reports"])
		if after["next_action"] != "done" || after["default_scope_complete"] != true {
			t.Errorf("expected next_action=done + complete, got %v / %v", after["next_action"], after["default_scope_complete"])
		}
	})

	t.Run("corrupted_and_uninitialized_workspaces", func(t *testing.T) {
		for _, tc := range []struct{ name, ws string }{
			{"nonexistent", fx["missing_ws"]},
			{"uninitialized", fx["uninit_ws"]},
			{"corrupt_preparation", fx["corrupt_prep"]},
			{"corrupt_studio_report", fx["corrupt_report"]},
		} {
			t.Run(tc.name, func(t *testing.T) {
				goCode, goOut, goErr := runCLI(t, root, env, goBin, "progress", "--workspace", tc.ws)
				if goCode != 2 {
					t.Fatalf("%s code=%d (%q), want 2", tc.name, goCode, goErr)
				}
				if string(goErr) != "progress blocked: workspace_artifact_unreadable\n" {
					t.Errorf("%s stderr=%q", tc.name, goErr)
				}
				doc := decodeJSONMap(t, tc.name, goOut)
				if doc["command"] != "progress" || doc["status"] != "blocked" || !strings.Contains(string(goOut), `"workspace_artifact_unreadable"`) {
					t.Errorf("%s unexpected envelope: %s", tc.name, goOut)
				}
			})
		}
	})

	t.Run("context_canceled_exit_130", func(t *testing.T) {
		origOut, origErr := os.Stdout, os.Stderr
		rOut, wOut, _ := os.Pipe()
		rErr, wErr, _ := os.Pipe()
		os.Stdout, os.Stderr = wOut, wErr
		code := handleProgressError(context.Canceled)
		_ = wOut.Close()
		_ = wErr.Close()
		os.Stdout, os.Stderr = origOut, origErr
		outBytes, _ := io.ReadAll(rOut)
		errBytes, _ := io.ReadAll(rErr)
		_ = rOut.Close()
		_ = rErr.Close()
		want := `{"command":"progress","completeness":"incomplete","details":null,"evidence_dir":null,"limitations":["cancelled"],"run_id":null,"status":"interrupted"}` + "\n"
		if code != exitInterrupted || string(errBytes) != "cancelled\n" || string(outBytes) != want {
			t.Errorf("cancel mismatch: code=%d stderr=%q stdout=%q", code, errBytes, outBytes)
		}
	})
}

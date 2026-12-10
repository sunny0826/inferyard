package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const progressFixturePy = `
import io, json, sys
from contextlib import redirect_stdout
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.cli import main as cli_main
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal
from inferyard.reporting.studio_report import write_studio_report

base = Path(sys.argv[1]).resolve()

def init_ws(path: Path, *bundles: str) -> None:
    argv = ["init", "--out", str(path), *[a for b in bundles for a in ("--bundle", b)]]
    buf = io.StringIO()
    with redirect_stdout(buf):
        code = cli_main(argv)
    if code != 0:
        raise RuntimeError(f"init failed ({code}): {buf.getvalue()}")

def wjson(path: Path, doc: dict) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(json_bytes(doc))

fresh_ws = base / "fresh 'ws' 01"
init_ws(fresh_ws)

ext_ws, ext_res, ext_rep = base / "ext-ws", base / "ext-results", base / "ext-reports"
init_ws(ext_ws, "zh-smoke")
wjson(ext_ws / "preflight/device-1/device-preflight.json", {
    "kind": "device_preflight.v1", "hardware": {"platform": "Darwin"}, "recommendation": {"status": "recommended"},
})
bp = ext_ws / "bundles/zh-smoke.json"
cand = ext_ws / "candidates/zh-smoke-1/candidate.toml"
cand.parent.mkdir(parents=True, exist_ok=True); cand.write_text("# candidate\n", encoding="utf-8")
wjson(cand.parent / "preparation.json", {"kind": "config_candidate.v1", "schema_version": 3, "bundle": str(bp), "candidate": str(cand)})
cfgp = ext_ws / "bound/zh-smoke-1/config.toml"
cfgp.parent.mkdir(parents=True, exist_ok=True); cfgp.write_text("# bound\n", encoding="utf-8")
wjson(cfgp.parent / "preparation.json", {"kind": "config_binding.v1", "schema_version": 3, "candidate": str(cand), "config": str(cfgp)})

bundle = json.loads(bp.read_text(encoding="utf-8"))
cfg = load_config(Path("cli/tests/fixtures/config/valid.toml")).config.to_dict()
cfg["schema_version"], cfg["model"]["display_name"] = SCHEMA_VERSION, "progress-cli-parity-model"
cfg["generation"]["seed_support"] = "supported"
cfg["conditions"].update(cache_policy="disabled", model_loaded=True)
cfg["bundle"] = {"path": str(bp), "version": bundle["version"]}
cfg["output"]["root"] = str(ext_res)
plan = compile_single_plan(cfg, bundle)
env_doc = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
    "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["fixture_flag"],
    "scaling_driver": "fixture_driver", "cpu_model": "Fixture CPU 8-Core", "logical_cpus": 8,
    "memory_total_bytes": 32 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "balance_performance", "swap_pages": {"pswpin": 0, "pswpout": 0},
}
rid = "20260101T000004Z-complete"
st = TrialJournal(
    ext_res, plan, plan["trials"][0]["trial_id"], deepcopy(cfg), bundle, run_id=rid, execution_mode="single",
    scoring_context=ScoringContext(), configuration_source={"media_type": "application/json", "data": json_bytes(cfg), "missing_reason": None},
)
for s in ("start", "end"): st.observe("environment", deepcopy(env_doc), stage=s)
st.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
st.observe("identity", {"verification": "verified", "source": "fixture"}, stage="post_probe")
cur = 10**9
for i, c in enumerate(bundle["cases"]):
    rq, t0, t1, ans = f"{rid}:formal:{i+1}", cur, cur + 20_000_000, c["reference_answer"] or "ok"
    cur = t1 + 50_000_000
    body = {"model": cfg["model"]["display_name"], "messages": [{"role": "user", "content": c["prompt"]}], "stream": True, "generation": cfg["generation"]}
    st.prepare_request(rq, "formal", i + 1, body)
    for et, ph, d, ns in (
        ("request_started", "formal", {"case_id": c["case_id"], "plan_index": i, "attempt": 1, "body": body}, t0 - 1),
        ("arrival_capture", "formal", {"streaming": True, "source": "decoded_delta"}, t0),
        ("http_response", "formal", {"status_code": 200}, t0 + 1_000_000),
        ("block_arrived", "formal", {"index": 1, "channel": "content"}, t0 + 2_000_000),
        ("content", "formal", {"text": ans}, t0 + 2_000_000),
        ("usage", "formal", {"completion_tokens": 12, "prompt_tokens": 18, "source": "endpoint.usage", "scope": "completion_tokens"}, t1 - 3_000_000),
        ("finish", "formal", {"raw_finish_reason": "stop"}, t1 - 2_000_000),
        ("engine_timings", "formal", capture_timings({"cache_n": 0, "prompt_n": 18, "predicted_n": 12, "prompt_ms": 10.0, "predicted_ms": 20.0}, final=True), t1 - 1_000_000),
        ("protocol_end", "formal", {}, t1),
        ("request_finished", "formal", {"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False, "error_category": None, "protocol_complete": True, "t_send_ns": t0, "t_first_content_ns": t0 + 2_000_000, "t_first_answer_ns": t0 + 2_000_000, "t_terminal_ns": t1, "content": ans, "reasoning": "", "completion_tokens": 12, "token_source": "endpoint.usage", "token_scope": "completion_tokens"}, t1),
        ("score", "scoring", score_case(c, ans, bundle["answer_policy"]), t1 + 1_000_000),
    ): st.event(et, ph, rq, d, monotonic_ns=ns)
st.sample({"phase": "formal", "request_id": None, "metric_name": "system_mem_available", "value": 8 * 1024**3, "unit": "bytes", "source": "fixture", "read_started_ns": 10**9 + 10, "read_finished_ns": 10**9 + 11, "server_pid": None, "process_start_ticks": None, "missing_reason": None})
st.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cur + 10**8)
st.seal(); st.close()
write_studio_report([ext_res / rid], ext_rep / "summary-1")

uninit = base / "uninitialized"; uninit.mkdir(parents=True)
cprep = base / "corrupt-prep"; cprep.mkdir(parents=True); (cprep / "preparation.json").write_text("{not json\n", encoding="utf-8")
crep = base / "corrupt-report"; init_ws(crep, "zh-smoke")
(crep / "reports/summary-1").mkdir(parents=True, exist_ok=True); (crep / "reports/summary-1/studio.json").write_text("{broken\n", encoding="utf-8")

print(json.dumps({
    "fresh_ws": str(fresh_ws), "ext_ws": str(ext_ws), "ext_results": str(ext_res), "ext_reports": str(ext_rep),
    "missing_reports": str(base / "no-reports-yet"), "missing_ws": str(base / "does-not-exist"),
    "uninit_ws": str(uninit), "corrupt_prep": str(cprep), "corrupt_report": str(crep),
}))
`

func TestW1b2aProgressCLICrossLanguageParity(t *testing.T) {
	root := repoRoot(t)
	goBin := buildGoCLI(t, root)
	env := append(os.Environ(), "PYTHONPATH="+filepath.Join(root, "cli", "src"), "INFERYARD_NO_DAEMON=1")

	var fx map[string]string
	if err := json.Unmarshal(runPyScript(t, root, progressFixturePy, t.TempDir()), &fx); err != nil {
		t.Fatalf("parse fixture map: %v", err)
	}

	t.Run("help_flags", func(t *testing.T) {
		for _, args := range [][]string{
			{"progress", "--help"},
			{"progress", "-h"},
			{"progress", "--workspace", "x", "--help"},
		} {
			goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
			pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
			if goCode != 0 || pyCode != 0 {
				t.Fatalf("%v codes: go=%d (%q) py=%d (%q)", args, goCode, goErr, pyCode, pyErr)
			}
			if len(goOut) == 0 || len(pyOut) == 0 || len(goErr) != 0 || len(pyErr) != 0 {
				t.Errorf("%v help streams: goOut=%d goErr=%q pyOut=%d pyErr=%q", args, len(goOut), goErr, len(pyOut), pyErr)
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
			pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
			if goCode != 2 || pyCode != 2 || len(goErr) == 0 || len(pyErr) == 0 {
				t.Fatalf("%v codes/stderr: go=%d (%q) py=%d (%q)", args, goCode, goErr, pyCode, pyErr)
			}
			var gDoc, pDoc map[string]any
			if err := json.Unmarshal(goOut, &gDoc); err != nil {
				t.Fatalf("%v go json: %v (%s)", args, err, goOut)
			}
			if err := json.Unmarshal(pyOut, &pDoc); err != nil {
				t.Fatalf("%v py json: %v (%s)", args, err, pyOut)
			}
			if gDoc["command"] != "progress" || gDoc["status"] != pDoc["status"] || gDoc["completeness"] != pDoc["completeness"] {
				t.Errorf("%v envelope mismatch:\nGO: %s\nPY: %s", args, goOut, pyOut)
			}
			if !strings.Contains(string(goOut), `"invalid_input"`) || !strings.Contains(string(pyOut), `"invalid_input"`) {
				t.Errorf("%v missing invalid_input:\nGO: %s\nPY: %s", args, goOut, pyOut)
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
		pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
		if goCode != 0 || pyCode != 0 {
			t.Fatalf("%s codes: go=%d (%q) py=%d (%q)", label, goCode, goErr, pyCode, pyErr)
		}
		if len(goErr) != 0 || len(pyErr) != 0 {
			t.Errorf("%s expected empty stderr: go=%q py=%q", label, goErr, pyErr)
		}
		wantCanonical := canonicalizeJSON(t, "py "+label, pyOut)
		if string(goOut) != wantCanonical {
			t.Fatalf("%s raw canonical JSON mismatch:\nGO: %s\nPY: %s", label, goOut, wantCanonical)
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
			assertSuccess(t, "symlink_ws", "progress", "--workspace", symWS)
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
				args := []string{"progress", "--workspace", tc.ws}
				goCode, goOut, goErr := runCLI(t, root, env, goBin, args...)
				pyCode, pyOut, pyErr := runPyInferyard(t, root, env, args...)
				if goCode != 2 || pyCode != 2 {
					t.Fatalf("%s codes: go=%d (%q) py=%d (%q)", tc.name, goCode, goErr, pyCode, pyErr)
				}
				if string(goErr) != string(pyErr) || string(goErr) != "progress blocked: workspace_artifact_unreadable\n" {
					t.Errorf("%s stderr mismatch: go=%q py=%q", tc.name, goErr, pyErr)
				}
				if want := canonicalizeJSON(t, "py "+tc.name, pyOut); string(goOut) != want {
					t.Errorf("%s envelope mismatch:\nGO: %s\nPY: %s", tc.name, goOut, want)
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

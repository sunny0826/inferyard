package progress

import (
	"path/filepath"
	"testing"
)

const pyBuildContextSpeedFixtureScript = `
import hashlib, json, sys
from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION as SV
from inferyard.adapters.requests import request_body
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.context_speed_plan import experiment_for
from inferyard.config.loader import load_config
from inferyard.config.planning import write_plan
from inferyard.contracts.context_speed_profile import GENERATION
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes as jb
from inferyard.evidence.journal import TrialJournal as TJ
from inferyard.evidence.reference import messages_sha256
from inferyard.runtime.batch_state import open_batch

ws = Path(sys.argv[1]).resolve()
results_dir = Path(sys.argv[2]).resolve()
stage = sys.argv[3]

bnd = json.loads((ws / "bundles" / "zh-context-speed.json").read_text(encoding="utf-8"))
lb = load_config(Path("cli/tests/fixtures/config/valid.toml"))
tpl = "fixture-template"
t_sha, b_sha, s_sha = hashlib.sha256(tpl.encode()).hexdigest(), "1" * 64, "2" * 64
c = lb.config.to_dict()
c.update(schema_version=SV, generation=deepcopy(GENERATION))
c["model"].update(template_sha256=t_sha, display_name="parity-speed-model")
c["engine"].update(
    adapter="prism_llama_server_v1", release=PRISM_BUILD, binary_sha256=b_sha, backend="cpu",
    startup_args=["-m", c["model"]["local_path"], "-c", "65536", "-np", "1", "--reasoning", "off", "--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "--jinja"],
)
c["conditions"].update(context_size=65536, slots=1, cache_policy="disabled", model_loaded=True)
c["execution"].update(repeats=1, concurrency=1, warmup_count=0, order="fixed", require_fresh_process=False)
c["bundle"]["version"] = bnd["version"]
c["bundle"]["path"] = "b.json"

def freeze(plan_dir, source_dir):
    stg = ws / "_cs_stg"
    stg.mkdir(parents=True, exist_ok=True)
    c2 = deepcopy(c); c2["bundle"]["path"] = "b.json"
    cr, br = jb(c2), jb(bnd)
    (stg / "c.json").write_bytes(cr); (stg / "b.json").write_bytes(br)
    exp = experiment_for(c2, bnd)
    exp["workloads"][0]["config"] = {"path": "c.json", "sha256": hashlib.sha256(cr).hexdigest()}
    exp["workloads"][0]["bundle"] = {"path": "b.json", "sha256": hashlib.sha256(br).hexdigest()}
    ef = stg / "e.json"; ef.write_bytes(jb(exp))
    write_plan(ef, plan_dir, source_directory=source_dir)
    return plan_dir / "plan.json"

def emit_speed_run(bdir, plan, loaded, idx, *, seal=True):
    cfg, bn = loaded.config.to_dict(), loaded.bundle.to_dict()
    tid, rid = plan["trials"][idx]["trial_id"], f"speed-run-{idx}"
    case = next(x for x in bn["cases"] if x["case_id"] == "context-speed-64k")
    st = TJ(bdir / "runs", plan, tid, cfg, bn, run_id=rid, execution_mode="experiment",
        scoring_context=ScoringContext(), configuration_source={"media_type": "application/json", "data": jb(cfg), "missing_reason": None})
    ep = cfg["endpoint"]
    st.observe("service_binding", {"schema_version": SV, "source": "frozen_configuration", "previous_endpoint": ep, "effective_endpoint": ep}, stage="prepare")
    env = {"platform": "Linux", "architecture": "x86_64", "kernel": "6.8.0", "cpu_model": "synth", "logical_cpus": 8, "memory_total_bytes": 16 * 1024**3, "gpu": {"backend": "not_used", "reason": "cpu_only_scope"}}
    for s in ("start", "end"): st.observe("environment", deepcopy(env), stage=s)
    st.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1, "default_generation_settings": {"n_ctx": 65536}, "model_path": cfg["model"]["local_path"], "chat_template": tpl}, stage="post_idle")
    st.observe("identity", {"verification": "verified", "environment": env, "files": [{"path": cfg["model"]["template_path"], "sha256": t_sha}, {"path": cfg["engine"]["binary_path"], "sha256": b_sha}]}, stage="post_probe")
    gk = ("seed", "temperature", "top_k", "top_p", "min_p", "presence_penalty", "repeat_penalty", "max_tokens")
    st.observe("effective_parameters", {"parameters": {k: {"verification": "verified", "requested": cfg["generation"][k], "effective": cfg["generation"][k]} for k in gk}}, stage="stream")
    st.observe("token_budgets", {"definition": "token-budgets.v2", "entries": [{"phase": "formal", "case_id": case["case_id"], "budget": {"verification": "verified", "source": "apply-template+tokenize:add_special,parse_special", "input_tokens": 100, "output_budget": 256, "template_prompt_sha256": "3" * 64}}]}, stage="prepare")
    rq = f"{rid}:formal:1"
    wb = {**request_body(cfg, case["prompt"], stream=True), "ignore_eos": True}
    eb = {"model": cfg["model"]["display_name"], "messages_sha256": messages_sha256(wb["messages"]), "stream": True, "generation": cfg["generation"]}
    st.prepare_request(rq, "formal", 1, wb)
    t0, t1 = 10**9, 2 * 10**9
    for et, ph, d, ns in (
        ("request_started", "formal", {"case_id": case["case_id"], "plan_index": 0, "attempt": 1, "body": eb}, t0 - 1),
        ("arrival_capture", "formal", {"streaming": True, "source": "decoded_delta"}, t0),
        ("http_response", "formal", {"status_code": 200}, t0 + 1),
        ("block_arrived", "formal", {"index": 1, "channel": "content"}, t0 + 2),
        ("content", "formal", {"text": "ok"}, t0 + 2),
        ("usage", "formal", {"completion_tokens": 256, "prompt_tokens": 100, "source": "endpoint.usage", "scope": "completion_tokens"}, t1 - 3),
        ("finish", "formal", {"raw_finish_reason": "length"}, t1 - 2),
        ("engine_timings", "formal", capture_timings({"cache_n": 0, "prompt_n": 100, "predicted_n": 256, "prompt_ms": 400.0, "predicted_ms": 500.0}, final=True), t1 - 1),
        ("protocol_end", "formal", {}, t1),
        ("request_finished", "formal", {"execution_state": "completed", "raw_finish_reason": "length", "budget_exhausted": True, "error_category": None, "protocol_complete": True, "t_send_ns": t0, "t_first_content_ns": t0 + 2, "t_first_answer_ns": t0 + 2, "t_terminal_ns": t1, "content": "ok", "reasoning": "", "completion_tokens": 256, "token_source": "endpoint.usage", "token_scope": "completion_tokens"}, t1),
        ("score", "scoring", score_case(case, "ok", bn["answer_policy"]), t1 + 1),
        ("idle_observed", "formal", {"state": "idle", "source": "/slots:is_processing"}, t1 + 2),
    ): st.event(et, ph, rq, d, monotonic_ns=ns)
    st.sample({"phase": "formal", "request_id": rq, "metric_name": "system_mem_available", "value": 8 * 1024**3, "unit": "bytes", "source": "fixture", "read_started_ns": t0 + 10, "read_finished_ns": t0 + 11, "server_pid": None, "process_start_ticks": None, "missing_reason": None})
    st.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=t1 + 10**9)
    if seal: st.seal()
    st.close()

source_dir = ws / "bound" / "zh-context-speed-1"
plan_file = freeze(results_dir / "speed-plan-1", source_dir)
if stage == "unsealed_batch":
    bdir = results_dir / "speed-batch-1"
    plan, loaded = open_batch(bdir, plan_file, False, source_identity=s_sha)
    emit_speed_run(bdir, plan, next(iter(loaded.values())), 0, seal=False)
elif stage == "sealed_batch":
    bdir = results_dir / "speed-batch-1"
    plan, loaded = open_batch(bdir, plan_file, False, source_identity=s_sha)
    emit_speed_run(bdir, plan, next(iter(loaded.values())), 0, seal=True)
`

func TestInspectWorkspaceContextSpeedParity(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "speed-ws")
	extRes := filepath.Join(base, "speed-ext-results")
	mustRunPython(t, pyInitWorkspaceScript, ws, "zh-context-speed")
	writeJSONFile(t, filepath.Join(ws, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})

	assertProgressParity(t, "context-speed-candidate-missing", InspectOptions{Workspace: ws, Results: extRes})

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
	docPlanMissing := assertProgressParity(t, "context-speed-plan-missing", InspectOptions{Workspace: ws, Results: extRes})
	if docPlanMissing["next_action"] != "freeze_plan" {
		t.Fatalf("expected freeze_plan, got %v", docPlanMissing["next_action"])
	}

	mustRunPython(t, pyBuildContextSpeedFixtureScript, ws, extRes, "unsealed_batch")
	docUnsealed := assertProgressParity(t, "context-speed-unsealed-batch", InspectOptions{Workspace: ws, Results: extRes})
	if docUnsealed["next_action"] != "run" {
		t.Fatalf("expected next_action=run while speed batch unsealed, got %v", docUnsealed["next_action"])
	}

	wsSealed := filepath.Join(base, "speed-ws-sealed")
	resSealed := filepath.Join(wsSealed, "results")
	mustRunPython(t, pyInitWorkspaceScript, wsSealed, "zh-context-speed")
	writeJSONFile(t, filepath.Join(wsSealed, "preflight", "device-1", "device-preflight.json"), map[string]any{
		"kind":           "device_preflight.v1",
		"hardware":       map[string]any{"platform": "Darwin"},
		"recommendation": map[string]any{"status": "recommended"},
	})
	mustRunPython(t, pyBuildContextSpeedFixtureScript, wsSealed, resSealed, "sealed_batch")
	docSealed := assertProgressParity(t, "context-speed-sealed-batch", InspectOptions{Workspace: wsSealed})
	if docSealed["next_action"] != "speed_results" {
		t.Fatalf("expected next_action=speed_results, got %v", docSealed["next_action"])
	}
}

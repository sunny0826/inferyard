package progress

const pyBuildRunsFixturesScript = `
import hashlib, json, sys
from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.loader import load_config
from inferyard.config.planning import write_plan
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal
from inferyard.reporting.studio_report import write_studio_report
from inferyard.runtime.batch_state import open_batch

ws = Path(sys.argv[1]).resolve()
ext_results = Path(sys.argv[2]).resolve()
ext_reports = Path(sys.argv[3]).resolve()
mode = sys.argv[4]

bundle_path = ws / "bundles" / "zh-smoke.json"
bundle = json.loads(bundle_path.read_text(encoding="utf-8"))
loaded = load_config(Path("cli/tests/fixtures/config/valid.toml"))
cfg = loaded.config.to_dict()
cfg["schema_version"] = SCHEMA_VERSION
cfg["model"]["display_name"] = "progress-parity-model"
cfg["generation"]["seed_support"] = "supported"
cfg["conditions"].update(cache_policy="disabled", model_loaded=True)
cfg["bundle"]["path"] = str(bundle_path)
cfg["bundle"]["version"] = bundle["version"]

SYNTHETIC_ENV = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
    "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["fixture_flag"],
    "scaling_driver": "fixture_driver", "cpu_model": "Fixture CPU 8-Core", "logical_cpus": 8,
    "memory_total_bytes": 32 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "balance_performance",
    "swap_pages": {"pswpin": 0, "pswpout": 0},
}

def emit_trial(out_root, plan, trial_id, run_id, *, exec_mode="single", completed_count=None, seal=True, config_override=None):
    c = deepcopy(config_override or cfg)
    st = TrialJournal(
        out_root, plan, trial_id, c, bundle, run_id=run_id, execution_mode=exec_mode,
        scoring_context=ScoringContext(),
        configuration_source={"media_type": "application/json", "data": json_bytes(c), "missing_reason": None},
    )
    st.observe("environment", deepcopy(SYNTHETIC_ENV), stage="start")
    st.observe("environment", deepcopy(SYNTHETIC_ENV), stage="end")
    st.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
    st.observe("identity", {"verification": "verified", "source": "fixture"}, stage="post_probe")
    cases = bundle["cases"]
    limit = len(cases) if completed_count is None else completed_count
    cursor = 10**9
    for idx, case in enumerate(cases[:limit]):
        req_id = f"{run_id}:formal:{idx+1}"
        body = {"model": c["model"]["display_name"], "messages": [{"role": "user", "content": case["prompt"]}], "stream": True, "generation": c["generation"]}
        st.prepare_request(req_id, "formal", idx + 1, body)
        t0, t1 = cursor, cursor + 20_000_000
        cursor = t1 + 50_000_000
        ans = case["reference_answer"] or "ok"
        st.event("request_started", "formal", req_id, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=t0 - 1)
        st.event("arrival_capture", "formal", req_id, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=t0)
        st.event("http_response", "formal", req_id, {"status_code": 200}, monotonic_ns=t0 + 1_000_000)
        st.event("block_arrived", "formal", req_id, {"index": 1, "channel": "content"}, monotonic_ns=t0 + 2_000_000)
        st.event("content", "formal", req_id, {"text": ans}, monotonic_ns=t0 + 2_000_000)
        st.event("usage", "formal", req_id, {"completion_tokens": 12, "prompt_tokens": 18, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=t1 - 3_000_000)
        st.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=t1 - 2_000_000)
        st.event("engine_timings", "formal", req_id, capture_timings({"cache_n": 0, "prompt_n": 18, "predicted_n": 12, "prompt_ms": 10.0, "predicted_ms": 20.0}, final=True), monotonic_ns=t1 - 1_000_000)
        st.event("protocol_end", "formal", req_id, {}, monotonic_ns=t1)
        st.event("request_finished", "formal", req_id, {"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False, "error_category": None, "protocol_complete": True, "t_send_ns": t0, "t_first_content_ns": t0 + 2_000_000, "t_first_answer_ns": t0 + 2_000_000, "t_terminal_ns": t1, "content": ans, "reasoning": "", "completion_tokens": 12, "token_source": "endpoint.usage", "token_scope": "completion_tokens"}, monotonic_ns=t1)
        st.event("score", "scoring", req_id, score_case(case, ans, bundle["answer_policy"]), monotonic_ns=t1 + 1_000_000)
    st.sample({"phase": "formal", "request_id": None, "metric_name": "system_mem_available", "value": 8 * 1024**3, "unit": "bytes", "source": "fixture", "read_started_ns": 10**9 + 10, "read_finished_ns": 10**9 + 11, "server_pid": None, "process_start_ticks": None, "missing_reason": None})
    reason = "plan_finished" if limit == len(cases) else "interrupted"
    st.event("run_stopped", "finalizing", None, {"reason": reason}, monotonic_ns=cursor + 10**8)
    if seal:
        st.seal()
    st.close()
    return out_root / run_id

def freeze_batch(batch_dir, repeats, source_dir):
    stg = ws / "_tmp_stage" / ("stg_" + batch_dir.name)
    stg.mkdir(parents=True, exist_ok=True)
    c = deepcopy(cfg); c["bundle"]["path"] = "b.json"
    cr, br = json_bytes(c), json_bytes(bundle)
    (stg / "c.json").write_bytes(cr); (stg / "b.json").write_bytes(br)
    exp = deepcopy(compile_single_plan(cfg, bundle)["experiment"])
    exp["workloads"][0]["repeats"] = repeats
    exp["budget"] = {k: (v * repeats if isinstance(v, (int, float)) and not isinstance(v, bool) else v) for k, v in exp["budget"].items()}
    exp["workloads"][0]["config"] = {"path": "c.json", "sha256": hashlib.sha256(cr).hexdigest()}
    exp["workloads"][0]["bundle"] = {"path": "b.json", "sha256": hashlib.sha256(br).hexdigest()}
    ef = stg / "e.json"; ef.write_bytes(json_bytes(exp))
    pdir = ws / "_tmp_stage" / ("plan_" + batch_dir.name)
    write_plan(ef, pdir, source_directory=source_dir)
    plan, _ = open_batch(batch_dir, pdir / "plan.json", False, source_identity="2" * 64)
    return plan

if mode == "single_partial_unsealed":
    c1 = deepcopy(cfg); c1["output"]["root"] = str(ws / "results")
    plan = compile_single_plan(c1, bundle)
    emit_trial(ws / "results", plan, plan["trials"][0]["trial_id"], "20260101T000001Z-single", completed_count=1, seal=False, config_override=c1)
elif mode == "single_unsealed_no_events":
    c1 = deepcopy(cfg); c1["output"]["root"] = str(ws / "results")
    plan = compile_single_plan(c1, bundle)
    run_dir = emit_trial(ws / "results", plan, plan["trials"][0]["trial_id"], "20260101T000001Z-noev", completed_count=0, seal=False, config_override=c1)
    (run_dir / "events.jsonl").unlink()
elif mode == "batch_resumable":
    bdir = ws / "results" / "batch-resumable"
    plan = freeze_batch(bdir, 1, ws / "bound" / "zh-smoke-1")
    emit_trial(bdir / "runs", plan, plan["trials"][0]["trial_id"], "20260101T000002Z-resumable", exec_mode="experiment", completed_count=1, seal=True)
elif mode == "batch_trial_pending":
    bdir = ws / "results" / "batch-two"
    plan = freeze_batch(bdir, 2, ws / "bound" / "zh-smoke-1")
    emit_trial(bdir / "runs", plan, plan["trials"][0]["trial_id"], "20260101T000003Z-trial1", exec_mode="experiment", completed_count=len(bundle["cases"]), seal=True)
elif mode == "complete_external_and_report":
    c1 = deepcopy(cfg); c1["output"]["root"] = str(ext_results)
    plan = compile_single_plan(c1, bundle)
    run_path = emit_trial(ext_results, plan, plan["trials"][0]["trial_id"], "20260101T000004Z-complete", completed_count=len(bundle["cases"]), seal=True, config_override=c1)
    other_cfg = deepcopy(cfg)
    other_cfg["output"]["root"] = str(ext_results)
    other_cfg["bundle"]["path"] = str((ext_results / "other-ws" / "bundles" / "zh-smoke.json").resolve())
    other_plan = compile_single_plan(other_cfg, bundle)
    emit_trial(ext_results, other_plan, other_plan["trials"][0]["trial_id"], "20260101T000005Z-foreign", completed_count=len(bundle["cases"]), seal=True, config_override=other_cfg)
    write_studio_report([run_path], ext_reports / "summary-1")
`

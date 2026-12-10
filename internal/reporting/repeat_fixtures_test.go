package reporting

const pyRepeatBatchFixturePart = `
ov_l, tc_l, cur = build_total_control_and_overhead("left", cfg_l, cfg_l_sha, plan_l, 1_000_000_000)
ov_r, tc_r, cur = build_total_control_and_overhead("right", cfg_r, cfg_r_sha, plan_r, cur + 100_000_000)

left_run, cur = build_trial(
    base / "runs", "run-left-01", cfg_l, bundle, plan_l, raw_toml,
    t0=cur + 100_000_000, dur_ns=52_000_000, collector_id="linux-resource.v2",
    with_samples=True, with_observer=True, with_boundary=True, with_periodic=True,
)
right_run, cur = build_trial(
    base / "runs", "run-right-01", cfg_r, bundle, plan_r, raw_toml,
    t0=cur + 100_000_000, dur_ns=48_000_000, collector_id="linux-resource.v2",
    with_samples=True, with_observer=True, with_boundary=True, with_periodic=True,
)
fail_run, cur = build_trial(
    base / "runs", "run-fail-01", cfg_r, bundle, plan_r, raw_toml,
    t0=cur + 100_000_000, dur_ns=60_000_000, collector_id="linux-resource.v2",
    with_samples=True, with_observer=True, with_boundary=True, with_periodic=True,
    answer_suffix=" [wrong]",
)

import shutil
unsealed_right = base / "runs" / "run-right-unsealed"
shutil.copytree(right_run, unsealed_right)
(unsealed_right / "manifest.json").unlink()

inc_store = TrialJournal(
    base / "runs", plan_r, plan_r["trials"][0]["trial_id"], cfg_r, bundle,
    run_id="run-incomplete-01", execution_mode="single", scoring_context=ScoringContext(),
    configuration_source={"media_type": "application/toml", "data": raw_toml, "missing_reason": None},
)
inc_store.observe("environment", deepcopy(ENV_SNAP), stage="start")
inc_store.observe("environment", deepcopy(ENV_SNAP), stage="end")
inc_store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
inc_store.observe("identity", {"verification": "verified", "runtime_library_hashes": {"lib": "a"*64}}, stage="post_probe")
inc_store.observe("collector", {"schema_version": SCHEMA_VERSION, "collector": "linux-resource.v2", "sensors": {"sources": []}, "interval_ms": cfg_r["telemetry"]["interval_ms"]}, stage="prepare")
inc_store.event("run_stopped", "finalizing", None, {"reason": "user_cancelled"}, monotonic_ns=cur + 50_000_000)
inc_store.seal()
inc_store.close()
incomplete_run = inc_store.path

from inferyard.config.plan_inputs import runtime_snapshot
from inferyard.config.planning import plan_hash
from inferyard.config.toml_writer import render
rep_batch = base / "repeat_batch"
fp_dir = rep_batch / "frozen-plan"
(fp_dir / "configs").mkdir(parents=True)
(fp_dir / "bundles").mkdir(parents=True)
(fp_dir / "runtime-configs").mkdir(parents=True)
cfg_src_path = Path("cli/tests/fixtures/config/valid.toml")
rep_cfg_dict = load_config(cfg_src_path).config.to_dict()
rep_cfg_dict["bundle"]["version"] = bundle["version"]
cfg_src_bytes = render(rep_cfg_dict).encode("utf-8")
bnd_bytes = json_bytes(bundle)
(fp_dir / "configs" / "w1.toml").write_bytes(cfg_src_bytes)
(fp_dir / "bundles" / "w1.json").write_bytes(bnd_bytes)
rep_workload = {
    "workload_id": "w-rep", "purpose": "quality",
    "config": {"path": "configs/w1.toml", "sha256": sha256_bytes(cfg_src_bytes)},
    "bundle": {"path": "bundles/w1.json", "sha256": sha256_bytes(bnd_bytes)},
    "protocol": {"kind": "fixed", "case_ids": case_ids},
    "repeats": 2, "input_target_tokens": None, "output_budget_tokens": 512,
    "timeout_seconds": 180, "overhead_budget_seconds": 10.0,
}
binding, snap_bytes = runtime_snapshot(rep_workload, cfg_src_bytes, str(cfg_src_path.parent.resolve()))
(fp_dir / binding["config"]["path"]).write_bytes(snap_bytes)
snap_cfg = json.loads(snap_bytes.decode("utf-8"))
rep_exp = {
    "schema_version": SCHEMA_VERSION, "experiment_id": "exp-repeat-01", "name": "Repeat fixture",
    "definition_versions": dict(DEFAULT_DEFINITION_VERSIONS),
    "execution": dict(FIXED_SERIAL_EXECUTION),
    "comparison": {"mode": "side-by-side", "factor": None},
    "budget": {
        "max_requests": 100, "max_wall_seconds": 3600,
        "min_disk_bytes": snap_cfg["output"]["min_disk_bytes"],
        "min_available_memory_bytes": snap_cfg["output"]["min_available_memory_bytes"],
    },
    "workloads": [rep_workload],
}
rep_plan = compile_plan(rep_exp)
rep_plan["runtime_bindings"] = [binding]
rep_plan["plan_sha256"] = plan_hash(rep_plan)
(fp_dir / "plan.json").write_bytes(json_bytes(rep_plan))
(rep_batch / "batch.json").write_bytes(json_bytes({
    "schema_version": SCHEMA_VERSION, "plan_sha256": rep_plan["plan_sha256"],
    "diagnostic": False, "tool_source_sha256": tool_sha,
}))
rep_runs_dir = rep_batch / "runs"
rep_runs_dir.mkdir(parents=True)
prev_rep_id = None
for r_idx, trial in enumerate(rep_plan["trials"]):
    rep_run_id = f"rep-run-{r_idx+1:02d}"
    t_store = TrialJournal(
        rep_runs_dir, rep_plan, trial["trial_id"], snap_cfg, bundle,
        run_id=rep_run_id, execution_mode="experiment", scoring_context=ScoringContext(),
        configuration_source={"media_type": "application/toml", "data": cfg_src_bytes, "missing_reason": None},
    )
    t_store.observe("service_binding", {"effective_endpoint": snap_cfg["endpoint"], "previous_run_id": prev_rep_id}, stage="prepare")
    t_store.observe("environment", deepcopy(ENV_SNAP), stage="start")
    t_store.observe("environment", deepcopy(ENV_SNAP), stage="end")
    t_store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
    t_store.observe("identity", {"verification": "verified", "runtime_library_hashes": {"lib": "a"*64}}, stage="post_probe")
    t_store.observe("collector", {"schema_version": SCHEMA_VERSION, "collector": "linux-resource.v2", "sensors": {"sources": []}, "interval_ms": snap_cfg["telemetry"]["interval_ms"]}, stage="prepare")
    sc = ScoringContext()
    sc.prepare(bundle["cases"])
    t_cur = cur + (r_idx + 1) * 500_000_000
    for ci, case in enumerate(bundle["cases"]):
        req_id = f"rep-run-{r_idx+1:02d}:formal:{ci+1}"
        ans = case["reference_answer"]
        body = {"model": snap_cfg["model"]["display_name"], "messages": [{"role": "user", "content": case["prompt"]}], "stream": True, "generation": snap_cfg["generation"]}
        t_store.prepare_request(req_id, "formal", ci + 1, body)
        s_ns = t_cur
        e_ns = s_ns + (50 + r_idx * 12 + ci * 5) * 1_000_000
        t_store.event("request_started", "formal", req_id, {"case_id": case["case_id"], "plan_index": ci, "attempt": 1, "body": body}, monotonic_ns=s_ns - 1)
        t_store.event("content", "formal", req_id, {"text": ans}, monotonic_ns=s_ns + 2_000_000)
        t_store.event("usage", "formal", req_id, {"completion_tokens": 20, "prompt_tokens": 30, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=e_ns - 200_000)
        t_store.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=e_ns - 100_000)
        t_store.event("protocol_end", "formal", req_id, {}, monotonic_ns=e_ns)
        t_store.event("request_finished", "formal", req_id, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": s_ns, "t_first_content_ns": s_ns + 2_000_000, "t_first_answer_ns": s_ns + 2_000_000,
            "t_terminal_ns": e_ns, "content": ans, "reasoning": "",
            "completion_tokens": 20, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=e_ns)
        t_store.event("score", "scoring", req_id, sc.score(case["case_id"], ans, bundle["answer_policy"], finish_reason="stop"), monotonic_ns=e_ns + 100_000)
        t_cur = e_ns + 5_000_000
    t_store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=t_cur)
    t_store.seal()
    t_store.close()
    prev_rep_id = rep_run_id

unsealed_rep_batch = base / "repeat_batch_unsealed"
shutil.copytree(rep_batch, unsealed_rep_batch)
(unsealed_rep_batch / "runs" / "rep-run-02" / "manifest.json").unlink()

print(json.dumps({
    "left_run": str(left_run),
    "right_run": str(right_run),
    "fail_run": str(fail_run),
    "incomplete_run": str(incomplete_run),
    "unsealed_right": str(unsealed_right),
    "left_overhead": str(ov_l),
    "right_overhead": str(ov_r),
    "ext_live_total_v2": str(tc_l),
    "repeat_batch": str(rep_batch),
    "unsealed_repeat_batch": str(unsealed_rep_batch),
}))
`

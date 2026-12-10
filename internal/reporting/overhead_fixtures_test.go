package reporting

const pyFixtureOverheadPart = `
def load_base_inputs(root: Path, model_name="parity-model-q4"):
    cfg_path = Path("cli/tests/fixtures/config/valid.toml")
    loaded = load_config(cfg_path)
    cfg = loaded.config.to_dict()
    cfg["schema_version"] = SCHEMA_VERSION
    cfg["model"]["display_name"] = model_name
    cfg["generation"]["seed_support"] = "supported"
    cfg["conditions"].update(cache_policy="disabled", model_loaded=True, require_epp_match=False)
    cfg["output"]["root"] = str(root)
    cfg["telemetry"]["interval_ms"] = 100
    core = json.loads(bundle_bytes("zh-core").decode("utf-8"))
    cases = [deepcopy(next(c for c in core["cases"] if c["category"] == cat)) for cat in ("qa", "extraction")]
    bundle = deepcopy(core)
    bundle["schema_version"] = SCHEMA_VERSION
    bundle["cases"] = cases
    cfg["bundle"]["version"] = bundle["version"]
    exp = {
        "schema_version": SCHEMA_VERSION,
        "experiment_id": "exp-parity-01",
        "name": "Parity overhead fixture",
        "definition_versions": dict(DEFAULT_DEFINITION_VERSIONS),
        "execution": dict(FIXED_SERIAL_EXECUTION),
        "comparison": {"mode": "side-by-side", "factor": None},
        "performance_environment": {"max_external_cpu_percent": 50.0, "max_external_interval_seconds": 10.0},
        "budget": {
            "max_requests": 100, "max_wall_seconds": 3600,
            "min_disk_bytes": cfg["output"]["min_disk_bytes"],
            "min_available_memory_bytes": cfg["output"]["min_available_memory_bytes"],
        },
        "workloads": [{
            "workload_id": "w1", "purpose": "performance",
            "config": {"path": "config.frozen.json", "sha256": sha256_bytes(json_bytes(cfg))},
            "bundle": {"path": "bundle.json", "sha256": sha256_bytes(json_bytes(bundle))},
            "protocol": {"kind": "fixed", "case_ids": [c["case_id"] for c in cases]},
            "repeats": 1, "input_target_tokens": None, "output_budget_tokens": cfg["generation"]["max_tokens"],
            "timeout_seconds": cfg["execution"]["timeout_seconds"], "overhead_budget_seconds": 10.0,
        }],
    }
    plan = compile_plan(exp)
    return cfg, bundle, plan, cfg_path.read_bytes()

def cpu_row(ep, start_ns, end_ns, phase, req_id, host_busy, host_idle, svc_ticks):
    return {
        "source": "linux.proc.host_minus_bound_pid.v1",
        "read_started_ns": start_ns, "read_finished_ns": end_ns,
        "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"],
        "boot_id": BOOT_ID, "clock_ticks_per_second": 100,
        "host_ticks": [host_busy, 0, 0, host_idle, 0, 0, 0, 0],
        "service_ticks": svc_ticks, "missing_reason": None, "phase": phase, "request_id": req_id,
    }

def build_trial(parent: Path, run_id: str, cfg, bundle, plan, raw_toml, *, t0: int, dur_ns: int,
                collector_id: str, with_samples: bool, with_observer: bool, with_boundary: bool,
                with_periodic: bool, first_off: int = 2_000_000, pred_ms: float = 40.0,
                block_step_ns: int = 1_000_000, answer_suffix: str = ""):
    store = TrialJournal(
        parent, plan, plan["trials"][0]["trial_id"], cfg, bundle,
        run_id=run_id, execution_mode="single", scoring_context=ScoringContext(),
        configuration_source={"media_type": "application/toml", "data": raw_toml, "missing_reason": None},
    )
    ep = cfg["endpoint"]
    store.observe("environment", deepcopy(ENV_SNAP), stage="start")
    store.observe("environment", deepcopy(ENV_SNAP), stage="end")
    store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
    store.observe("identity", {"verification": "verified", "runtime_library_hashes": {"lib": "a"*64}}, stage="post_probe")
    store.observe("collector", {"schema_version": SCHEMA_VERSION, "collector": collector_id, "sensors": {"sources": []}, "interval_ms": cfg["telemetry"]["interval_ms"]}, stage="prepare")
    if with_observer:
        store.observe("observer", observer_contract(cfg["telemetry"]["interval_ms"]), stage="prepare")
    if with_boundary:
        store.observe("boundary_observer", boundary_contract(), stage="prepare")

    cur = t0
    host_busy, host_idle, svc_ticks = 100, 10000, 10
    if with_periodic:
        store.observation("external-cpu.jsonl", cpu_row(ep, cur - 10_000_000, cur - 9_000_000, "formal", None, host_busy, host_idle, svc_ticks))
        store.observation("environment.jsonl", {"monotonic_ns": cur - 8_000_000, "phase": "formal", "snapshot": deepcopy(ENV_SNAP)})
        store.observation("schedule.jsonl", {"scheduled_ns": cur - 10_000_000, "actual_ns": cur - 9_900_000, "late_ns": 100_000, "collector_work_ns": 50_000})

    for idx, case in enumerate(bundle["cases"]):
        req_id = f"{run_id}:formal:{idx+1}"
        ans = case["reference_answer"] + answer_suffix
        body = {"model": cfg["model"]["display_name"], "messages": [{"role": "user", "content": case["prompt"]}], "stream": True, "generation": cfg["generation"]}
        store.prepare_request(req_id, "formal", idx + 1, body)
        if with_boundary:
            b_start, b_end = cur, cur + 100_000
            store.observation("request-environment.jsonl", {
                "phase": "formal", "request_id": req_id, "boundary": "before_send",
                "read_started_ns": b_start, "read_finished_ns": b_end,
                "environment": deepcopy(ENV_SNAP),
                "cpu": cpu_row(ep, b_start + 10_000, b_end - 10_000, "formal", req_id, host_busy, host_idle, svc_ticks),
            })
            cur = b_end + 100_000
        start, end = cur, cur + dur_ns
        if with_periodic:
            host_busy += 10
            host_idle += 990
            svc_ticks += 5
            store.observation("external-cpu.jsonl", cpu_row(ep, start - 50_000, start - 10_000, "formal", req_id, host_busy, host_idle, svc_ticks))
            store.observation("environment.jsonl", {"monotonic_ns": start + dur_ns // 2, "phase": "formal", "snapshot": deepcopy(ENV_SNAP)})
        store.event("request_started", "formal", req_id, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=start - 1)
        store.event("arrival_capture", "formal", req_id, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=start)
        store.event("http_response", "formal", req_id, {"status_code": 200}, monotonic_ns=start + 100_000)
        for bi in range(1, 22):
            bts = start + first_off + (bi - 1) * block_step_ns
            store.event("block_arrived", "formal", req_id, {"index": bi, "channel": "content"}, monotonic_ns=bts)
            if bi == 1:
                store.event("content", "formal", req_id, {"text": ans}, monotonic_ns=bts)
        store.event("usage", "formal", req_id, {"completion_tokens": 20, "prompt_tokens": 30, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=end - 200_000)
        store.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=end - 150_000)
        timings = capture_timings({"cache_n": 0, "prompt_n": 30, "predicted_n": 20, "prompt_ms": 15.0, "predicted_ms": pred_ms}, final=True)
        store.event("engine_timings", "formal", req_id, timings, monotonic_ns=end - 100_000)
        store.event("protocol_end", "formal", req_id, {}, monotonic_ns=end)
        store.event("request_finished", "formal", req_id, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": start, "t_first_content_ns": start + first_off, "t_first_answer_ns": start + first_off,
            "t_terminal_ns": end, "content": ans, "reasoning": "",
            "completion_tokens": 20, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=end)
        store.event("score", "scoring", req_id, score_case(case, ans, bundle["answer_policy"]), monotonic_ns=end + 100_000)
        store.event("idle_observed", "formal", req_id, {"state": "idle", "source": "/slots:is_processing"}, monotonic_ns=end + 200_000)
        if with_samples:
            store.sample({
                "phase": "formal", "request_id": req_id, "metric_name": "service_rss",
                "value": 512 * 1024**2, "unit": "bytes", "source": "parity_fixture",
                "read_started_ns": start + 500_000, "read_finished_ns": start + 600_000,
                "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": None,
            })
        host_busy += 10
        host_idle += 990
        svc_ticks += 5
        if with_periodic:
            store.observation("external-cpu.jsonl", cpu_row(ep, end + 10_000, end + 50_000, "formal", req_id, host_busy, host_idle, svc_ticks))
        if with_boundary:
            a_start, a_end = end + 100_000, end + 200_000
            store.observation("request-environment.jsonl", {
                "phase": "formal", "request_id": req_id, "boundary": "after_terminal",
                "read_started_ns": a_start, "read_finished_ns": a_end,
                "environment": deepcopy(ENV_SNAP),
                "cpu": cpu_row(ep, a_start + 10_000, a_end - 10_000, "formal", req_id, host_busy, host_idle, svc_ticks),
            })
            cur = a_end + 10_000_000
        else:
            cur = end + 10_000_000

    store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cur)
    store.seal()
    store.close()
    return store.path, cur + 10_000_000

cfg, bundle, plan, raw_toml = load_base_inputs(base / "work")
cfg_sha, bnd_sha, tool_sha = sha256_bytes(json_bytes(cfg)), sha256_bytes(json_bytes(bundle)), tool_source_hash()
case_ids = [c["case_id"] for c in bundle["cases"]]

def make_overhead_dir(out: Path, *, kind_ver: int, tol: float = 0.2, extras: bool = False, on_dur: int = 52_000_000, t_cursor: int = 10_000_000_000):
    out.mkdir(parents=True, exist_ok=False)
    proto = freeze_protocol(
        case_ids=case_ids, interval_ms=cfg["telemetry"]["interval_ms"],
        tolerance_ratio=tol, max_wall_seconds=60.0,
        config_sha256=cfg_sha, bundle_sha256=bnd_sha, tool_source_sha256=tool_sha,
        common_observer=(kind_ver == 2), boundary_observer=(kind_ver == 3),
        first_event_tolerance_ratio=0.2 if extras else None,
        engine_rate_tolerance_ratio=0.2 if extras else None,
        block_gap_tolerance_ms=5.0 if extras else None,
    )
    atomic_bytes(out / "protocol.json", json_bytes(proto))
    trials = []
    for idx, mode in enumerate(ORDER):
        is_on = mode == "on"
        coll = "linux-resource.v2" if is_on else ("environment-only.v1" if kind_ver == 2 else "boundary-only.v1" if kind_ver == 3 else "resource_off")
        arm_dir, t_cursor = build_trial(
            out / f"{idx+1:02}-{mode}", f"ov{kind_ver}-{idx+1}-{mode}", cfg, bundle, plan, raw_toml,
            t0=t_cursor, dur_ns=on_dur if is_on else 50_000_000,
            collector_id=coll, with_samples=is_on,
            with_observer=(kind_ver == 2), with_boundary=(kind_ver == 3),
            with_periodic=(is_on or kind_ver == 2),
            first_off=2_050_000 if is_on else 2_000_000,
            pred_ms=40.5 if is_on else 40.0,
            block_step_ns=1_050_000 if is_on else 1_000_000,
        )
        td = read_trial(arm_dir)
        trials.append({
            "mode": mode, "protocol_sha256": proto["protocol_sha256"], "run_id": td["run"]["run_id"],
            "completed": True, "path": str(arm_dir.relative_to(out)),
            "manifest_sha256": sha256_file(arm_dir / "manifest.json"),
            "requests": [request_projection(r, first_events=extras, engine_rates=extras, block_gaps=extras) for r in td["requests"]],
        })
    atomic_bytes(out / "trials.json", json_bytes(trials))
    res = assess_overhead(proto, trials)
    res.update(execution_exit_code=0, elapsed_seconds=1.0, performance_comparison_eligible=False)
    atomic_bytes(out / "result.json", json_bytes(res))
    return out, t_cursor

ov1, cur = make_overhead_dir(base / "ov_v1", kind_ver=1, t_cursor=10_000_000_000)
ov2, cur = make_overhead_dir(base / "ov_v2", kind_ver=2, t_cursor=cur)
ov3, cur = make_overhead_dir(base / "ov_v3", kind_ver=3, extras=True, t_cursor=cur)
ov3_nb, cur = make_overhead_dir(base / "ov_v3_nobind", kind_ver=3, extras=True, t_cursor=cur)
ov_fail, cur = make_overhead_dir(base / "ov_fail", kind_ver=3, tol=0.01, extras=True, on_dur=65_000_000, t_cursor=cur)
`

package reporting

import (
	"encoding/json"
	"testing"
)

type extOverheadFixtures struct {
	ExtClosed        string `json:"ext_closed"`
	ExtConditional   string `json:"ext_conditional"`
	ExtNativeTools   string `json:"ext_native_tools"`
	ExtV1            string `json:"ext_v1"`
	ExtLiveTotalV2   string `json:"ext_live_total_v2"`
	OverheadV1       string `json:"overhead_v1"`
	OverheadV2       string `json:"overhead_v2"`
	OverheadV3       string `json:"overhead_v3"`
	OverheadV3NoBind string `json:"overhead_v3_nobind"`
	OverheadTotal    string `json:"overhead_total_only"`
	OverheadFail     string `json:"overhead_fail"`
	TargetRun        string `json:"target_run"`
	MismatchTarget   string `json:"mismatch_target"`
}

const pyFixtureTotalControlPart = `
guard_policy = {"interval_seconds": 0.5, "max_cpu_temp_c": 95}
guard_pol_sha = digest(guard_policy)
tc_spec = {
    "schema_version": 3, "definition": "total_observer_control.v2", "case_ids": case_ids,
    "tolerance_ratio": 0.2, "max_wall_seconds": 60.0, "max_guard_gap_ns": 5_000_000_000,
    "tool_source_sha256": tool_sha, "config_sha256": cfg_sha, "bundle_sha256": bnd_sha,
    "guardian_policy_sha256": guard_pol_sha,
    "trial_plan_path": str(base / "measurement-plan.json"),
    "trial_plan_sha256": plan["plan_sha256"],
    "trial_id": plan["trials"][0]["trial_id"],
}
tc_proto_hash = digest(tc_spec)
tc_store = ExtensionJournal(base / "ext_live_tc")
tc_root = tc_store.path
tc_store.snapshot("plan.json", {"spec": tc_spec})
tc_store.snapshot("measurement-plan.json", plan)
tc_store.snapshot("identity.json", {"verification": "verified"})

arms_rows, children = [], []
tc_start_ns = cur
for idx, mode in enumerate(ORDER):
    arm_begin = cur
    if mode == "on":
        arm_dir, cur = build_trial(
            tc_root / "observer-arms", f"tc-arm-{idx+1}-on", cfg, bundle, plan, raw_toml,
            t0=cur + 1_000_000, dur_ns=52_000_000, collector_id="linux-resource.v2",
            with_samples=True, with_observer=False, with_boundary=True, with_periodic=True,
        )
        td = read_trial(arm_dir)
        arm_end = cur + 1_000_000
        cur = arm_end + 1_000_000
        rel = str(arm_dir.relative_to(tc_root))
        m_sha = sha256_file(arm_dir / "manifest.json")
        children.append({"path": rel, "manifest_sha256": m_sha})
        arms_rows.append({
            "mode": "on", "client_pid": 1001, "clock_id": CLOCK_ID,
            "begin_ns": arm_begin, "after_close_ns": arm_end, "finalized": True,
            "protocol_sha256": tc_proto_hash,
            "tool_source_sha256": tool_sha, "config_sha256": cfg_sha, "bundle_sha256": bnd_sha,
            "coverage": [*COVERAGE, "offline_reconstruction"],
            "measurement_path": "run_trial.v1", "trial_plan_sha256": plan["plan_sha256"],
            "trial_path": rel, "trial_manifest_sha256": m_sha,
            "requests": projected_arm_requests(td["requests"]),
        })
    else:
        ev_list = []
        r_cur = cur + 1_000_000
        for ci, case in enumerate(bundle["cases"]):
            req_id = f"base-{idx+1}:formal:{ci+1}"
            s_ns, e_ns = r_cur, r_cur + 50_000_000
            ev_list.append({"event_type": "request_started", "phase": "formal", "request_id": req_id, "data": {"case_id": case["case_id"]}, "monotonic_ns": s_ns})
            ev_list.append({"event_type": "request_finished", "phase": "formal", "request_id": req_id, "data": {
                "execution_state": "completed", "t_send_ns": s_ns, "t_terminal_ns": e_ns,
                "content": case["reference_answer"], "reasoning": "",
                "completion_tokens": 20, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
            }, "monotonic_ns": e_ns})
            r_cur = e_ns + 10_400_000
        base_rows = formal_requests_from_events(ev_list)
        arm_end = r_cur + 11_000_000
        cur = arm_end + 1_000_000
        b_name = f"baseline-{idx+1}.json"
        tc_store.snapshot(b_name, {
            "definition": "trial_control_baseline.v1", "run_id": f"baseline-{idx+1}",
            "clock_id": CLOCK_ID, "snapshots": {"plan.json": plan, "config.frozen.json": cfg, "bundle.json": bundle},
            "events": ev_list, "observations": [], "requests": base_rows,
            "preservation": "memory_during_arm_file_after_measured_close",
        })
        arms_rows.append({
            "mode": "off", "client_pid": 1001, "clock_id": CLOCK_ID,
            "begin_ns": arm_begin, "after_close_ns": arm_end, "finalized": True,
            "protocol_sha256": tc_proto_hash,
            "tool_source_sha256": tool_sha, "config_sha256": cfg_sha, "bundle_sha256": bnd_sha,
            "coverage": [],
            "measurement_path": "run_trial.v1", "trial_plan_sha256": plan["plan_sha256"],
            "baseline_path": b_name,
            "requests": projected_arm_requests(base_rows),
        })

guard_samples = []
g_ts = tc_start_ns - 1_000_000
while g_ts <= cur + 1_000_000:
    guard_samples.append({"monotonic_ns": g_ts, "safe": True, "environment_identity": deepcopy(ENV_SNAP)})
    g_ts += 500_000_000
if guard_samples[-1]["monotonic_ns"] < cur + 1_000_000:
    guard_samples.append({"monotonic_ns": cur + 1_000_000, "safe": True, "environment_identity": deepcopy(ENV_SNAP)})
(tc_root / "guardian.jsonl").write_bytes(b"".join(json_bytes(s) for s in guard_samples))
guard_doc = {
    "policy_sha256": guard_pol_sha, "policy": guard_policy, "clock_id": CLOCK_ID,
    "pid": 2002, "process_start_ticks": 555, "samples": guard_samples,
}
tc_store.snapshot("child-evidence.json", children)
tc_pkt = {"spec": tc_spec, "rows": arms_rows, "guard": guard_doc, "evidence_kind": "live"}
tc_store.snapshot("run.json", {"kind": "extension_packet.v2", "origin": "live_driver", "tool_source_sha256": tool_sha, "evidence_kind": "live"})
tc_store.snapshot("packet.json", tc_pkt)
tc_store.snapshot("summary.json", reduce_packet(tc_pkt))
tc_store.seal()
tc_store.close()

binding_doc = {"definition": "total_observer_binding.v1", "path": str(tc_root.resolve()), "manifest_sha256": sha256_file(tc_root / "manifest.json")}
atomic_bytes(ov3 / "total-control-binding.json", json_bytes(binding_doc))
ov_total = base / "ov_total_only"
ov_total.mkdir(parents=True, exist_ok=False)
atomic_bytes(ov_total / "total-control-binding.json", json_bytes(binding_doc))

target_run, cur = build_trial(
    base / "target_root", "target-run-01", cfg, bundle, plan, raw_toml,
    t0=cur + 100_000_000, dur_ns=51_000_000, collector_id="linux-resource.v2",
    with_samples=True, with_observer=True, with_boundary=True, with_periodic=True,
)
mismatch_target, _ = build_trial(
    base / "mismatch_root", "mismatch-run-01", cfg, bundle, plan, raw_toml,
    t0=cur + 100_000_000, dur_ns=51_000_000, collector_id="linux-resource.v2",
    with_samples=True, with_observer=True, with_boundary=True, with_periodic=True,
    answer_suffix=" [altered]",
)

print(json.dumps({
    "ext_closed": str(ext_closed),
    "ext_conditional": str(ext_cond),
    "ext_native_tools": str(ext_nt),
    "ext_v1": str(ext_v1),
    "ext_live_total_v2": str(tc_root),
    "overhead_v1": str(ov1),
    "overhead_v2": str(ov2),
    "overhead_v3": str(ov3),
    "overhead_v3_nobind": str(ov3_nb),
    "overhead_total_only": str(ov_total),
    "overhead_fail": str(ov_fail),
    "target_run": str(target_run),
    "mismatch_target": str(mismatch_target),
}))
`

func buildExtOverheadFixtures(t *testing.T) extOverheadFixtures {
	t.Helper()
	script := pyFixtureCommonPart + pyFixtureOverheadPart + pyFixtureTotalControlPart
	out := runPython(t, script, nil, t.TempDir())
	var f extOverheadFixtures
	if err := json.Unmarshal(out, &f); err != nil {
		t.Fatalf("parse fixture paths: %v\nraw: %s", err, string(out))
	}
	return f
}

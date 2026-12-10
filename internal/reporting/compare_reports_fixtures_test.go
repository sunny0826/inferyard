package reporting

import (
	"encoding/json"
	"testing"
)

type compareReportsFixtures struct {
	LeftRun             string `json:"left_run"`
	RightRun            string `json:"right_run"`
	FailRun             string `json:"fail_run"`
	IncompleteRun       string `json:"incomplete_run"`
	UnsealedRight       string `json:"unsealed_right"`
	LeftOverhead        string `json:"left_overhead"`
	RightOverhead       string `json:"right_overhead"`
	ExtLiveTotalV2      string `json:"ext_live_total_v2"`
	RepeatBatch         string `json:"repeat_batch"`
	UnsealedRepeatBatch string `json:"unsealed_repeat_batch"`
}

const pyCompareRunsFixturePart = `
base = Path(sys.argv[1]).resolve()

_orig_observe = TrialJournal.observe
def _rich_observe(self, kind, payload, *, stage, key=None):
    if kind == "collector" and payload.get("collector") == "linux-resource.v2":
        payload = {
            **payload, "boot_id": BOOT_ID, "clock_ticks_per_second": 100, "page_size_bytes": 4096,
            "cpu_scope": "bound_pid_all_threads_excludes_child_processes",
            "swap_scope": "host_including_swap_and_zram_not_model_attribution",
        }
    return _orig_observe(self, kind, payload, stage=stage, key=key)
TrialJournal.observe = _rich_observe

_orig_sample = TrialJournal.sample
def _rich_sample(self, s):
    if s.get("metric_name") == "service_rss" and s.get("source") == "parity_fixture":
        base_ns = s["read_started_ns"] - 500_000
        if not getattr(self, "_base_emitted", False):
            self._base_emitted = True
            for off in (50_000_000, 20_000_000):
                _orig_sample(self, {
                    **s, "phase": "baseline", "request_id": None, "source": "/proc/<pid>/status:VmRSS",
                    "read_started_ns": base_ns - off, "read_finished_ns": base_ns - off + 100_000,
                })
        s1 = {**s, "source": "/proc/<pid>/status:VmRSS", "read_started_ns": base_ns + 1_000_000, "read_finished_ns": base_ns + 1_100_000}
        s2 = {**s, "source": "/proc/<pid>/status:VmRSS", "read_started_ns": base_ns + 45_000_000, "read_finished_ns": base_ns + 45_100_000}
        _orig_sample(self, s1)
        return _orig_sample(self, s2)
    return _orig_sample(self, s)
TrialJournal.sample = _rich_sample

cfg_l, bundle, plan_base, raw_toml = load_base_inputs(base, model_name="parity-model-left")
cfg_r = deepcopy(cfg_l)
cfg_r["model"]["display_name"] = "parity-model-right"
cfg_r["model"]["repo"] = "fixture/model-right"

def make_model_plan(cfg_obj, bnd_obj, exp_id="exp-cmp-01", repeats=1):
    exp = {
        "schema_version": SCHEMA_VERSION,
        "experiment_id": exp_id,
        "name": "Compare reports fixture",
        "definition_versions": dict(DEFAULT_DEFINITION_VERSIONS),
        "execution": dict(FIXED_SERIAL_EXECUTION),
        "comparison": {"mode": "model", "factor": None},
        "performance_environment": {"max_external_cpu_percent": 50.0, "max_external_interval_seconds": 10.0},
        "resource_comparison": {
            "min_coverage_ratio": 0.5,
            "max_window_offset_difference": 0.2,
            "max_sample_gap_intervals": 2.0,
            "min_baseline_samples": 2,
        },
        "budget": {
            "max_requests": 100, "max_wall_seconds": 3600,
            "min_disk_bytes": cfg_obj["output"]["min_disk_bytes"],
            "min_available_memory_bytes": cfg_obj["output"]["min_available_memory_bytes"],
        },
        "workloads": [{
            "workload_id": "w1", "purpose": "performance",
            "config": {"path": "config.frozen.json", "sha256": sha256_bytes(json_bytes(cfg_obj))},
            "bundle": {"path": "bundle.json", "sha256": sha256_bytes(json_bytes(bnd_obj))},
            "protocol": {"kind": "fixed", "case_ids": [c["case_id"] for c in bnd_obj["cases"]]},
            "repeats": repeats, "input_target_tokens": None,
            "output_budget_tokens": cfg_obj["generation"]["max_tokens"],
            "timeout_seconds": cfg_obj["execution"]["timeout_seconds"], "overhead_budget_seconds": 10.0,
        }],
    }
    return compile_plan(exp)

plan_l = make_model_plan(cfg_l, bundle, "exp-cmp-01")
plan_r = make_model_plan(cfg_r, bundle, "exp-cmp-01")
cfg_l_sha = sha256_bytes(json_bytes(cfg_l))
cfg_r_sha = sha256_bytes(json_bytes(cfg_r))
bnd_sha = sha256_bytes(json_bytes(bundle))
tool_sha = tool_source_hash()
case_ids = [c["case_id"] for c in bundle["cases"]]

def build_total_control_and_overhead(tag, cfg_obj, cfg_hash, plan_obj, start_ns):
    cur = start_ns
    guard_policy = {"interval_seconds": 0.5, "max_cpu_temp_c": 95}
    guard_pol_sha = digest(guard_policy)
    tc_spec = {
        "schema_version": 3, "definition": "total_observer_control.v2", "case_ids": case_ids,
        "tolerance_ratio": 0.2, "max_wall_seconds": 60.0, "max_guard_gap_ns": 5_000_000_000,
        "tool_source_sha256": tool_sha, "config_sha256": cfg_hash, "bundle_sha256": bnd_sha,
        "guardian_policy_sha256": guard_pol_sha,
        "trial_plan_path": str(base / f"mplan-{tag}.json"),
        "trial_plan_sha256": plan_obj["plan_sha256"],
        "trial_id": plan_obj["trials"][0]["trial_id"],
    }
    tc_proto_hash = digest(tc_spec)
    tc_store = ExtensionJournal(base / f"ext_tc_{tag}")
    tc_root = tc_store.path
    tc_store.snapshot("plan.json", {"spec": tc_spec})
    tc_store.snapshot("measurement-plan.json", plan_obj)
    tc_store.snapshot("identity.json", {"verification": "verified"})
    arms_rows, children = [], []
    tc_start = cur
    for idx, mode in enumerate(ORDER):
        arm_begin = cur
        if mode == "on":
            arm_dir, cur = build_trial(
                tc_root / "observer-arms", f"tc-{tag}-{idx+1}-on", cfg_obj, bundle, plan_obj, raw_toml,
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
                "tool_source_sha256": tool_sha, "config_sha256": cfg_hash, "bundle_sha256": bnd_sha,
                "coverage": [*COVERAGE, "offline_reconstruction"],
                "measurement_path": "run_trial.v1", "trial_plan_sha256": plan_obj["plan_sha256"],
                "trial_path": rel, "trial_manifest_sha256": m_sha,
                "requests": projected_arm_requests(td["requests"]),
            })
        else:
            ev_list = []
            r_cur = cur + 1_000_000
            for ci, case in enumerate(bundle["cases"]):
                req_id = f"base-{tag}-{idx+1}:formal:{ci+1}"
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
                "definition": "trial_control_baseline.v1", "run_id": f"baseline-{tag}-{idx+1}",
                "clock_id": CLOCK_ID, "snapshots": {"plan.json": plan_obj, "config.frozen.json": cfg_obj, "bundle.json": bundle},
                "events": ev_list, "observations": [], "requests": base_rows,
                "preservation": "memory_during_arm_file_after_measured_close",
            })
            arms_rows.append({
                "mode": "off", "client_pid": 1001, "clock_id": CLOCK_ID,
                "begin_ns": arm_begin, "after_close_ns": arm_end, "finalized": True,
                "protocol_sha256": tc_proto_hash,
                "tool_source_sha256": tool_sha, "config_sha256": cfg_hash, "bundle_sha256": bnd_sha,
                "coverage": [], "measurement_path": "run_trial.v1", "trial_plan_sha256": plan_obj["plan_sha256"],
                "baseline_path": b_name, "requests": projected_arm_requests(base_rows),
            })
    guard_samples = []
    g_ts = tc_start - 1_000_000
    while g_ts <= cur + 1_000_000:
        guard_samples.append({"monotonic_ns": g_ts, "safe": True, "environment_identity": deepcopy(ENV_SNAP)})
        g_ts += 500_000_000
    if guard_samples[-1]["monotonic_ns"] < cur + 1_000_000:
        guard_samples.append({"monotonic_ns": cur + 1_000_000, "safe": True, "environment_identity": deepcopy(ENV_SNAP)})
    (tc_root / "guardian.jsonl").write_bytes(b"".join(json_bytes(s) for s in guard_samples))
    guard_doc = {"policy_sha256": guard_pol_sha, "policy": guard_policy, "clock_id": CLOCK_ID, "pid": 2002, "process_start_ticks": 555, "samples": guard_samples}
    tc_store.snapshot("child-evidence.json", children)
    tc_pkt = {"spec": tc_spec, "rows": arms_rows, "guard": guard_doc, "evidence_kind": "live"}
    tc_store.snapshot("run.json", {"kind": "extension_packet.v2", "origin": "live_driver", "tool_source_sha256": tool_sha, "evidence_kind": "live"})
    tc_store.snapshot("packet.json", tc_pkt)
    tc_store.snapshot("summary.json", reduce_packet(tc_pkt))
    tc_store.seal()
    tc_store.close()
    ov_dir = base / f"ov_{tag}"
    ov_dir.mkdir(parents=True, exist_ok=False)
    binding_doc = {"definition": "total_observer_binding.v1", "path": str(tc_root.resolve()), "manifest_sha256": sha256_file(tc_root / "manifest.json")}
    atomic_bytes(ov_dir / "total-control-binding.json", json_bytes(binding_doc))
    return ov_dir, tc_root, cur
`

func buildCompareReportsFixtures(t *testing.T) compareReportsFixtures {
	t.Helper()
	idx := findSubstringIndex(pyFixtureOverheadPart, "\ncfg, bundle, plan, raw_toml = load_base_inputs")
	if idx < 0 {
		t.Fatal("cannot find overhead fixture helper boundary")
	}
	script := pyFixtureCommonPart + pyFixtureOverheadPart[:idx] + "\n" +
		pyCompareRunsFixturePart + "\n" + pyRepeatBatchFixturePart
	out := runPython(t, script, nil, t.TempDir())
	var f compareReportsFixtures
	if err := json.Unmarshal(out, &f); err != nil {
		t.Fatalf("parse compare reports fixtures: %v\nraw: %s", err, string(out))
	}
	return f
}

func findSubstringIndex(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

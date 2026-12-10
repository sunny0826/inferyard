package reporting

import (
	"encoding/json"
	"testing"
)

const buildFixturesScript = `
import json, sys
from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION, __version__
from inferyard._io import sha256_bytes
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.loader import load_config
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal
from inferyard.evidence.reference import snapshot_filename
from inferyard.evidence.trial_evidence import TrialEvidence
from inferyard.evidence.trial_reads import INPUT_FILES

base_dir = Path(sys.argv[1])
core = json.loads(bundle_bytes("zh-core").decode("utf-8"))
cases_by_id = {c["case_id"]: deepcopy(c) for c in core["cases"]}

inst17 = deepcopy(cases_by_id["instruction-17"])
indented_inst17 = "\n".join("  " + line for line in inst17["reference_answer"].split("\n"))
math_case = {
    "case_id": "math-decimal-01", "category": "math", "prompt": "计算长度",
    "reference_answer": "10.10米",
    "rules": {"expected": 10.1, "absolute_tolerance": 0, "relative_tolerance": 0, "unit": "米"},
}
qa_case = next(deepcopy(c) for c in core["cases"] if c["category"] == "qa")
ext_case = next(deepcopy(c) for c in core["cases"] if c["category"] == "extraction")
cls_case = next(deepcopy(c) for c in core["cases"] if c["category"] == "classification")
str_case = next(deepcopy(c) for c in core["cases"] if c["category"] == "structured")
svg_ok_case = {"case_id": "svg-icon-01", "category": "svg", "prompt": "绘制矩形", "reference_answer": "", "rules": {}}
svg_bad_case = {"case_id": "svg-malformed-02", "category": "svg", "prompt": "损坏 SVG", "reference_answer": "", "rules": {}}

fixture_cases = [inst17, math_case, qa_case, ext_case, cls_case, str_case, svg_ok_case, svg_bad_case]
answers = {
    "instruction-17": indented_inst17,
    "math-decimal-01": "10.10米",
    qa_case["case_id"]: qa_case["reference_answer"],
    ext_case["case_id"]: ext_case["reference_answer"],
    cls_case["case_id"]: cls_case["reference_answer"],
    str_case["case_id"]: str_case["reference_answer"],
    "svg-icon-01": "<think>plan</think>\n` + "```svg" + `\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 16 16\"><rect width=\"16\" height=\"16\"/></svg>\n` + "```" + `",
    "svg-malformed-02": "<svg><rect></svg>",
}

SYNTHETIC_ENV = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
    "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["fixture_flag"],
    "scaling_driver": "fixture_driver", "cpu_model": "Fixture CPU 12-Core", "logical_cpus": 12,
    "memory_total_bytes": 40 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "balance_performance",
    "swap_pages": {"pswpin": 0, "pswpout": 0},
}

def build_v2_run(root: Path, run_id: str, seal: bool, model_name: str = "parity-model-q4"):
    cfg_path = Path("cli/tests/fixtures/config/valid.toml")
    loaded = load_config(cfg_path)
    config = loaded.config.to_dict()
    config["schema_version"] = SCHEMA_VERSION
    config["model"]["display_name"] = model_name
    config["generation"]["seed_support"] = "supported"
    config["conditions"].update(cache_policy="disabled", model_loaded=True)
    config["output"]["root"] = str(root)

    bundle = deepcopy(core)
    bundle["schema_version"] = SCHEMA_VERSION
    bundle["cases"] = deepcopy(fixture_cases)
    config["bundle"]["version"] = bundle["version"]

    plan = compile_single_plan(config, bundle)
    raw_toml = cfg_path.read_bytes()
    store = TrialJournal(
        root, plan, plan["trials"][0]["trial_id"], config, bundle,
        run_id=run_id, execution_mode="single", scoring_context=ScoringContext(),
        configuration_source={"media_type": "application/toml", "data": raw_toml, "missing_reason": None},
    )
    store.observe("environment", deepcopy(SYNTHETIC_ENV), stage="start")
    store.observe("environment", deepcopy(SYNTHETIC_ENV), stage="end")
    store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
    store.observe("identity", {"verification": "verified", "source": "parity_fixture"}, stage="post_probe")

    cursor = 10**9
    for idx, case in enumerate(bundle["cases"]):
        req_id = f"{run_id}:formal:{idx+1}"
        body = {
            "model": config["model"]["display_name"],
            "messages": [{"role": "user", "content": case["prompt"]}],
            "stream": True, "generation": config["generation"],
        }
        store.prepare_request(req_id, "formal", idx + 1, body)
        start, end = cursor, cursor + (idx + 1) * 50_000_000
        cursor = end + 100_000_000
        ans = answers[case["case_id"]]
        store.event("request_started", "formal", req_id, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=start - 1)
        store.event("arrival_capture", "formal", req_id, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=start)
        store.event("http_response", "formal", req_id, {"status_code": 200}, monotonic_ns=start + 1_000_000)
        mid = len(ans) // 2
        store.event("block_arrived", "formal", req_id, {"index": 1, "channel": "content"}, monotonic_ns=start + 2_000_000)
        store.event("content", "formal", req_id, {"text": ans[:mid]}, monotonic_ns=start + 2_000_000)
        store.event("block_arrived", "formal", req_id, {"index": 2, "channel": "content"}, monotonic_ns=start + 12_000_000)
        store.event("content", "formal", req_id, {"text": ans[mid:]}, monotonic_ns=start + 12_000_000)
        store.event("block_arrived", "formal", req_id, {"index": 3, "channel": "content"}, monotonic_ns=start + 25_000_000)
        store.event("usage", "formal", req_id, {"completion_tokens": 10 + idx, "prompt_tokens": 20 + idx, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=end - 3_000_000)
        store.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=end - 2_000_000)
        timings = capture_timings({"cache_n": 0, "prompt_n": 20 + idx, "predicted_n": 10 + idx, "prompt_ms": 12.5 + idx, "predicted_ms": 40.0 + idx * 5.0}, final=True)
        store.event("engine_timings", "formal", req_id, timings, monotonic_ns=end - 1_000_000)
        store.event("protocol_end", "formal", req_id, {}, monotonic_ns=end)
        store.event("request_finished", "formal", req_id, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": start, "t_first_content_ns": start + 2_000_000, "t_first_answer_ns": start + 2_000_000,
            "t_terminal_ns": end, "content": ans, "reasoning": "",
            "completion_tokens": 10 + idx, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=end)
        store.event("score", "scoring", req_id, score_case(case, ans, bundle["answer_policy"]), monotonic_ns=end + 1_000_000)
        store.event("idle_observed", "formal", req_id, {"state": "idle", "source": "/slots:is_processing"}, monotonic_ns=end + 2_000_000)
        ep = config["endpoint"]
        store.sample({
            "phase": "formal", "request_id": req_id, "metric_name": "system_mem_available",
            "value": (8 * 1024**3) - idx * 1024**2, "unit": "bytes", "source": "parity_fixture",
            "read_started_ns": start + 5_000_000, "read_finished_ns": start + 6_000_000,
            "server_pid": None, "process_start_ticks": None, "missing_reason": None,
        })
        store.sample({
            "phase": "formal", "request_id": req_id, "metric_name": "service_rss",
            "value": (6 * 1024**3) + idx * 2 * 1024**2, "unit": "bytes", "source": "parity_fixture",
            "read_started_ns": start + 7_000_000, "read_finished_ns": start + 8_000_000,
            "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"],
            "missing_reason": None,
        })

    store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cursor + 100_000_000)
    if seal:
        store.seal()
    store.close()
    return store.path

def convert_to_v1(v2_dir: Path, v1_dir: Path):
    ev = TrialEvidence(v2_dir)
    v1_dir.mkdir(parents=True, exist_ok=True)
    for kind, fname in INPUT_FILES.items():
        (v1_dir / fname).write_bytes(json_bytes(ev.input(kind)))
    for log_name in ("events.jsonl", "memory.jsonl", "environment.jsonl", "schedule.jsonl"):
        (v1_dir / log_name).write_bytes((v2_dir / log_name).read_bytes())
    for kind, stage, fname in (
        ("environment", "start", "environment.start.json"),
        ("environment", "end", "environment.end.json"),
        ("service_properties", "post_idle", "service.props.json"),
        ("identity", "post_probe", "identity.json"),
    ):
        obs = ev.observation(kind, stage=stage)
        if obs is not None:
            (v1_dir / fname).write_bytes(json_bytes(obs))
    src = ev.configuration_source()
    if src["data"] is not None:
        (v1_dir / "config.input.toml").write_bytes(src["data"])
    run_doc = ev.input("run")
    run_id = run_doc["run_id"]
    events, _ = ev.checked_jsonl("events.jsonl")
    ordinal = 0
    for event in events:
        if event["event_type"] == "request_started":
            ordinal += 1
            (v1_dir / snapshot_filename(run_id, event["phase"], ordinal)).write_bytes(json_bytes(ev.request_body(event)))
    files = {}
    for entry in sorted(v1_dir.iterdir(), key=lambda p: p.name):
        raw = entry.read_bytes()
        files[entry.name] = {"sha256": sha256_bytes(raw), "bytes": len(raw), "derived": False}
    manifest = {
        "schema_version": SCHEMA_VERSION, "run_id": run_id, "sealed": True, "files": files,
        "kind": run_doc["kind"], "execution_mode": run_doc["execution_mode"],
        "origin": run_doc["origin"], "experiment_id": run_doc["experiment_id"], "trial_id": run_doc["trial_id"],
    }
    (v1_dir / "manifest.json").write_bytes(json_bytes(manifest))
    return v1_dir

v2_sealed = build_v2_run(base_dir / "v2-sealed-root", "parity-v2-sealed", seal=True, model_name="parity-model-v2")
v2_for_v1 = build_v2_run(base_dir / "v2-for-v1-root", "parity-v1-sealed", seal=True, model_name="hf")
v1_sealed = convert_to_v1(v2_for_v1, base_dir / "v1-sealed-run")
v2_unsealed = build_v2_run(base_dir / "v2-unsealed-root", "parity-v2-unsealed", seal=False, model_name="parity-unsealed")

print(json.dumps({
    "tool_version": __version__,
    "v2_sealed": str(v2_sealed.resolve()),
    "v1_sealed": str(v1_sealed.resolve()),
    "v2_unsealed": str(v2_unsealed.resolve()),
}))
`

type parityFixtureSet struct {
	ToolVersion string `json:"tool_version"`
	V2Sealed    string `json:"v2_sealed"`
	V1Sealed    string `json:"v1_sealed"`
	V2Unsealed  string `json:"v2_unsealed"`
}

func generateParityFixtures(t *testing.T) parityFixtureSet {
	t.Helper()
	out := runPython(t, buildFixturesScript, nil, t.TempDir())
	var fs parityFixtureSet
	if err := json.Unmarshal(out, &fs); err != nil {
		t.Fatalf("parse fixture paths: %v\nraw: %s", err, string(out))
	}
	return fs
}

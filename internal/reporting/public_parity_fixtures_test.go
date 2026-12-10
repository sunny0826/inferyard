package reporting

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

const buildPublicFixturesScript = `
import json, sys
from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.loader import load_config
from inferyard.config.planning import compile_plan
from inferyard.config.single_plan import compile_single_plan
from inferyard.config.toml_writer import render as render_toml
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.json_digest import SCORER_VERSION, digest as json_digest
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal

base = Path(sys.argv[1])
core = json.loads(bundle_bytes("zh-core").decode("utf-8"))
by_id = {c["case_id"]: deepcopy(c) for c in core["cases"]}
cases = [
    deepcopy(by_id["instruction-17"]),
    next(deepcopy(c) for c in core["cases"] if c["category"] == "qa"),
    next(deepcopy(c) for c in core["cases"] if c["category"] == "extraction"),
]
answers = {c["case_id"]: c["reference_answer"] for c in cases}

ENV = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "fixture-kernel",
    "os_release": {"ID": "fixture", "VERSION_ID": "1"}, "cpu_flags": ["fixture_flag"],
    "scaling_driver": "fixture_driver", "cpu_model": "Fixture CPU 12-Core", "logical_cpus": 12,
    "memory_total_bytes": 40 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "SECRET-custom-epp", "swap_pages": {"pswpin": 0, "pswpout": 0},
}

bundle = deepcopy(core)
bundle["schema_version"] = SCHEMA_VERSION
bundle["cases"] = deepcopy(cases)
bundle_path = base / "fixture-bundle.json"
bundle_path.write_bytes(json_bytes(bundle))

base_cfg = load_config(Path("cli/tests/fixtures/config/valid.toml")).config.to_dict()

def make_cfg(root: Path, model: Path, tmpl: Path, host="127.0.0.1", port="8080", name="public-parity-model"):
    cfg = deepcopy(base_cfg)
    cfg["schema_version"] = SCHEMA_VERSION
    cfg["model"].update(display_name=name, local_path=str(model.resolve()), template_path=str(tmpl.resolve()))
    cfg["engine"]["startup_args"] = [
        "-m", str(model.resolve()), "--chat-template-file", str(tmpl.resolve()),
        "--host", host, "--port", port, "--ctx-size", "4096",
    ]
    cfg["bundle"].update(path=str(bundle_path.resolve()), version=bundle["version"])
    cfg["generation"]["seed_support"] = "supported"
    cfg["conditions"].update(cache_policy="disabled", model_loaded=True, epp="SECRET-custom-epp", background_load="SECRET-background")
    cfg["output"]["root"] = str(root.resolve())
    return cfg

def build_prism_run(root: Path, run_id: str, cfg: dict, seal=True, repeats=2, sections=True):
    exp = {
        "schema_version": SCHEMA_VERSION, "experiment_id": f"{run_id}-exp",
        "name": "Public parity experiment",
        "definition_versions": {"measurement": "phase2.v1", "scoring": SCORER_VERSION, "comparison": "phase2.v1"},
        "execution": {"concurrency": 1, "automatic_retries": 0, "order": "fixed", "seed": None, "service_transition": "operator_verified"},
        "comparison": {"mode": "side-by-side", "factor": None},
        "budget": {"max_requests": len(cases) * repeats, "max_wall_seconds": 3600, "min_disk_bytes": 1024**3, "min_available_memory_bytes": 1024**3},
        "workloads": [{
            "workload_id": "quality-main", "purpose": "quality",
            "config": {"path": "config.json", "sha256": json_digest(cfg)},
            "bundle": {"path": "bundle.json", "sha256": json_digest(bundle)},
            "protocol": {"kind": "fixed", "case_ids": [c["case_id"] for c in cases]},
            "repeats": repeats, "timeout_seconds": 180, "overhead_budget_seconds": 30,
            "input_target_tokens": None, "output_budget_tokens": 512,
        }],
    }
    if sections:
        exp["performance_environment"] = {"max_external_cpu_percent": 10, "max_external_interval_seconds": 1}
        exp["goodput_thresholds"] = {"quality_state": "pass", "e2e_latency_ms_max": 5000}
        exp["safety"] = {"interval_seconds": 5, "max_external_cpu_percent": 80, "check_environment": True}
    plan = compile_plan(exp)
    store = TrialJournal(
        root, plan, plan["trials"][0]["trial_id"], cfg, bundle,
        run_id=run_id, execution_mode="experiment", scoring_context=ScoringContext(),
        configuration_source={"media_type": "application/json", "data": json_bytes(cfg), "missing_reason": None},
    )
    store.observe("environment", deepcopy(ENV), stage="start")
    store.observe("environment", deepcopy(ENV), stage="end")
    store.observe("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, stage="post_idle")
    store.observe("identity", {"verification": "verified", "source": "parity_fixture"}, stage="post_probe")

    cursor = 10**9
    for idx, case in enumerate(cases):
        rid = f"{run_id}:formal:{idx+1}"
        body = {"model": cfg["model"]["display_name"], "messages": [{"role": "user", "content": case["prompt"]}], "stream": True, "generation": cfg["generation"]}
        store.prepare_request(rid, "formal", idx + 1, body)
        start, end = cursor, cursor + (idx + 1) * 40_000_000
        cursor = end + 100_000_000
        ans = answers[case["case_id"]]
        mid = len(ans) // 2
        store.event("request_started", "formal", rid, {"case_id": case["case_id"], "plan_index": idx, "attempt": 1, "body": body}, monotonic_ns=start - 1)
        store.event("arrival_capture", "formal", rid, {"streaming": True, "source": "decoded_delta"}, monotonic_ns=start)
        store.event("http_response", "formal", rid, {"status_code": 200}, monotonic_ns=start + 1_000_000)
        store.event("block_arrived", "formal", rid, {"index": 1, "channel": "content"}, monotonic_ns=start + 2_000_000)
        store.event("content", "formal", rid, {"text": ans[:mid]}, monotonic_ns=start + 2_000_000)
        store.event("block_arrived", "formal", rid, {"index": 2, "channel": "content"}, monotonic_ns=start + 12_000_000)
        store.event("content", "formal", rid, {"text": ans[mid:]}, monotonic_ns=start + 12_000_000)
        store.event("usage", "formal", rid, {"completion_tokens": 12 + idx, "prompt_tokens": 24 + idx, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=end - 3_000_000)
        store.event("finish", "formal", rid, {"raw_finish_reason": "stop"}, monotonic_ns=end - 2_000_000)
        timings = capture_timings({"cache_n": 0, "prompt_n": 24 + idx, "predicted_n": 12 + idx, "prompt_ms": 10.0 + idx, "predicted_ms": 30.0 + idx * 4.0}, final=True)
        store.event("engine_timings", "formal", rid, timings, monotonic_ns=end - 1_000_000)
        store.event("protocol_end", "formal", rid, {}, monotonic_ns=end)
        store.event("request_finished", "formal", rid, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": start, "t_first_content_ns": start + 2_000_000, "t_first_answer_ns": start + 2_000_000,
            "t_terminal_ns": end, "content": ans, "reasoning": "",
            "completion_tokens": 12 + idx, "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=end)
        store.event("score", "scoring", rid, score_case(case, ans, bundle["answer_policy"]), monotonic_ns=end + 1_000_000)
        store.event("idle_observed", "formal", rid, {"state": "idle", "source": "/slots:is_processing"}, monotonic_ns=end + 2_000_000)
        ep = cfg["endpoint"]
        store.sample({"phase": "formal", "request_id": rid, "metric_name": "system_mem_available", "value": (8 * 1024**3) - idx * 1024**2, "unit": "bytes", "source": "parity_fixture", "read_started_ns": start + 5_000_000, "read_finished_ns": start + 6_000_000, "server_pid": None, "process_start_ticks": None, "missing_reason": None})
        store.sample({"phase": "formal", "request_id": rid, "metric_name": "service_rss", "value": (6 * 1024**3) + idx * 2 * 1024**2, "unit": "bytes", "source": "parity_fixture", "read_started_ns": start + 7_000_000, "read_finished_ns": start + 8_000_000, "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": None})
    store.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=cursor + 100_000_000)
    if seal:
        store.seal()
    store.close()
    return store.path

def build_local_run(root: Path):
    cfg = deepcopy(base_cfg)
    cfg["schema_version"] = SCHEMA_VERSION
    cfg["definition"] = "local-engine-config.v1"
    cfg["bundle"].update(path=str(bundle_path.resolve()), version=bundle["version"])
    cfg["model"] = {"display_name": "Local", "repo": "local", "revision": "frozen", "kind": "directory", "local_path": str((base / "lm").resolve()), "packing": "4bit", "template_path": str((base / "lt.jinja").resolve()), "template_sha256": "3" * 64}
    cfg["engine"] = {"adapter": "local_openai_v1", "family": "mlx-lm", "backend": "metal", "installation_path": str((base / "rt.json").resolve()), "installation_sha256": "4" * 64, "startup_args": ["-I", "-B", "/srv.py", "--model", "/m"], "working_directory": str(base.resolve()), "environment": {"PYTHONDONTWRITEBYTECODE": "1", "HF_HUB_OFFLINE": "1", "TRANSFORMERS_OFFLINE": "1"}, "served_model": "formal-local"}
    cfg["generation"] = {"temperature": 0, "max_tokens": 512}
    for f in ("threads", "threads_batch", "slots"):
        cfg["conditions"].pop(f, None)
    cfg["conditions"].update(cache_policy="unknown", ac_online=True, model_loaded=True)
    cfg["safety"] = {"interval_seconds": 0.5, "check_environment": True}
    cfg["output"]["root"] = str(root.resolve())
    plan = compile_single_plan(cfg, bundle)
    store = TrialJournal(root, plan, plan["trials"][0]["trial_id"], cfg, bundle, run_id="local-engine-sealed", execution_mode="single", scoring_context=ScoringContext(), configuration_source={"media_type": "application/json", "data": json_bytes(cfg), "missing_reason": None})
    store.observe("environment", deepcopy(ENV), stage="start")
    store.observe("environment", deepcopy(ENV), stage="end")
    store.event("run_stopped", "finalizing", None, {"reason": "user_cancelled"}, monotonic_ns=10**9)
    store.seal()
    store.close()
    return store.path

ma, ta = base / "model-a.gguf", base / "tmpl-a.jinja"
ma.write_bytes(b"gguf-a")
ta.write_text("{{ messages }}")
mb, tb = base / "relocated" / "model-b.gguf", base / "relocated" / "tmpl-b.jinja"
mb.parent.mkdir(parents=True, exist_ok=True)
mb.write_bytes(b"gguf-b")
tb.write_text("{{ messages }}")

pcfg = make_cfg(base / "run-primary-root", ma, ta)
prun = build_prism_run(base / "run-primary-root", "public-primary", pcfg, seal=True, repeats=2, sections=True)
urun = build_prism_run(base / "run-unsealed-root", "public-unsealed", pcfg, seal=False, repeats=1, sections=False)
ocfg = make_cfg(base / "run-other-root", ma, ta, name="other-model")
ocfg["conditions"]["threads"] = 8
orun = build_prism_run(base / "run-other-root", "public-other", ocfg, seal=True, repeats=1, sections=False)
lrun = build_local_run(base / "run-local-root")

mpath = base / "matching-config.toml"
mpath.write_text(render_toml(pcfg), encoding="utf-8")
rcfg = make_cfg(base / "relocated-out", mb, tb, host="::1", port="18080")
rcfg["engine"]["startup_args"] = ["--model=" + str(mb.resolve()), "--chat-template-file=" + str(tb.resolve()), "--host=::1", "--port=18080", "--ctx-size", "4096"]
rpath = base / "relocated-config.toml"
rpath.write_text(render_toml(rcfg), encoding="utf-8")
xcfg = deepcopy(pcfg)
xcfg["conditions"]["threads"] += 1
xcfg["conditions"]["epp"] = "different-epp"
xpath = base / "mismatch-config.toml"
xpath.write_text(render_toml(xcfg), encoding="utf-8")

print(json.dumps({
    "primary_run": str(prun.resolve()), "other_run": str(orun.resolve()),
    "unsealed_run": str(urun.resolve()), "local_engine_run": str(lrun.resolve()),
    "matching_config": str(mpath.resolve()), "relocated_config": str(rpath.resolve()),
    "mismatch_config": str(xpath.resolve()),
}))
`

type publicFixtureSet struct {
	PrimaryRun      string `json:"primary_run"`
	OtherRun        string `json:"other_run"`
	UnsealedRun     string `json:"unsealed_run"`
	LocalEngineRun  string `json:"local_engine_run"`
	MatchingConfig  string `json:"matching_config"`
	RelocatedConfig string `json:"relocated_config"`
	MismatchConfig  string `json:"mismatch_config"`
}

func generatePublicFixtures(t *testing.T) publicFixtureSet {
	t.Helper()
	out := runPython(t, buildPublicFixturesScript, nil, t.TempDir())
	var fs publicFixtureSet
	if err := json.Unmarshal(out, &fs); err != nil {
		t.Fatalf("parse public fixtures: %v\nraw: %s", err, string(out))
	}
	return fs
}

func snapshotDirBytes(t *testing.T, root string) map[string][]byte {
	t.Helper()
	out := map[string][]byte{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = raw
		return nil
	})
	if err != nil {
		t.Fatalf("snapshotDirBytes(%s): %v", root, err)
	}
	return out
}

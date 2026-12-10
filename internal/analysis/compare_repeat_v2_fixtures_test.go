package analysis

import (
	"encoding/json"
	"testing"
)

func buildV2BatchFixtureViaPython(t *testing.T, eligible bool) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	script := `
import json, sys
from pathlib import Path
from inferyard.adapters.local_engines.protocol import queue as parse_queue, service as parse_service
from inferyard.adapters.requests import request_body
from inferyard.analysis.scoring import ScoringContext
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.comparison_plan import freeze
from inferyard.config.loader import load_config
from inferyard.config.local_engines.launch import startup
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.config.toml_writer import render
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal
from inferyard.platforms.identity import hash_file

tmp = Path(sys.argv[1]).resolve()
eligible = sys.argv[2] == "1"

bundle = json.loads(bundle_bytes("zh-smoke").decode("utf-8"))
bundle["cases"] = bundle["cases"][:1]
case = bundle["cases"][0]
cid = case["case_id"]
bundle_path = tmp / "bundle.json"
bundle_path.write_bytes(json_bytes(bundle))

model_dir = tmp / "model-dir"
model_dir.mkdir()
(model_dir / "config.json").write_text("{}")
(model_dir / "weights.safetensors").write_bytes(b"weights")
tmpl = model_dir / "chat_template.jinja"
tmpl.write_text("{{ messages }}")
tmpl_id = hash_file(tmpl)

side_meta = {}
def write_cfg(name, family):
    rt_dir = tmp / f"rt-{family}"
    rt_dir.mkdir()
    exe = rt_dir / "server"
    exe.write_bytes(f"exe-{family}".encode())
    exe_id = hash_file(exe)
    cfg = load_config(Path("cli/tests/fixtures/config/valid.toml")).config.to_dict()
    cfg["definition"] = "local-engine-config.v1"
    cfg["bundle"] = {"path": str(bundle_path), "version": bundle["version"]}
    served = model_dir.name
    args, _ = startup({"family": family, "executable": str(exe), "working_directory": str(tmp)}, model_dir, served, cfg["conditions"]["context_size"], 8080)
    decl = {"schema_version": 3, "definition": "local-engine-installation.v1", "family": family, "executable": str(exe), "working_directory": str(tmp), "runtime_roots": [str(rt_dir)], "environment": {"PYTHONDONTWRITEBYTECODE": "1"}}
    runtime = {"schema_version": 3, "definition": "local-engine-runtime.v1", "installation": decl, "python": None, "roots": [{"path": str(exe.resolve()), "entries": [{"path": exe.name, "sha256": exe_id.sha256, "size": exe_id.size, "symlink": None}]}], "unresolved_libraries": []}
    rt_path = tmp / f"runtime-{family}.json"
    rt_path.write_bytes(json_bytes(runtime))
    rt_id = hash_file(rt_path)
    cfg["model"] = {"display_name": "Local model", "repo": "local", "revision": "frozen", "kind": "directory", "local_path": str(model_dir), "packing": "4bit", "template_path": str(tmpl), "template_sha256": tmpl_id.sha256}
    cfg["engine"] = {"adapter": "local_openai_v1", "family": family, "backend": "metal", "installation_path": str(rt_path), "installation_sha256": rt_id.sha256, "startup_args": args, "working_directory": str(tmp), "environment": {"PYTHONDONTWRITEBYTECODE": "1"}, "served_model": served}
    cfg["generation"] = {"temperature": 0, "max_tokens": 16}
    for field in ("threads", "threads_batch", "slots"):
        cfg["conditions"].pop(field, None)
    cfg["conditions"].update(cache_policy="unknown", ac_online=True, model_loaded=True)
    cfg["execution"]["require_fresh_process"] = True
    cfg["execution"]["warmup_count"] = 0
    cfg["safety"] = {"interval_seconds": 0.5, "check_environment": True}
    side_meta[family] = (runtime, exe, exe_id, rt_id)
    p = tmp / f"{name}.toml"
    p.write_text(render(cfg), encoding="utf-8")
    return p

left_cfg = write_cfg("left", "mlx-lm")
right_cfg = write_cfg("right", "omlx")
plan_dir = tmp / "plan"
plan = freeze((left_cfg,), (right_cfg,), (str(bundle_path),), experiment_id="exp-v2-test", destination=plan_dir)

batch = tmp / "batch"
runs_dir = batch / "runs"
runs_dir.mkdir(parents=True)
(batch / "batch.json").write_bytes(json_bytes({
    "schema_version": 3, "plan_sha256": plan["plan_sha256"],
    "diagnostic": False, "tool_source_sha256": "9" * 64,
}))

import hashlib
_, loaded = read_frozen_plan(plan_dir / "plan.json")
sc = ScoringContext()
sc.prepare(bundle["cases"])
prev_run_id = None
trials_to_write = plan["trials"] if eligible else plan["trials"][:4]
for idx, trial in enumerate(trials_to_write):
    wid, tid = trial["workload_id"], trial["trial_id"]
    rid = f"run-{idx+1:02d}"
    lc = loaded[wid]
    cfg, bnd = lc.config.to_dict(), lc.bundle.to_dict()
    family = cfg["engine"]["family"]
    served = cfg["engine"]["served_model"]
    runtime, exe, exe_id, rt_id = side_meta[family]
    pid, ticks = 5000 + idx, 9000 + idx
    raw_argv = b"\0".join(a.encode() for a in [str(exe), *cfg["engine"]["startup_args"]]) + b"\0"
    svc = {
        "pid": pid, "start_ticks": ticks, "origin": cfg["endpoint"]["url"], "address": "127.0.0.1", "port": 8080,
        "executable_sha256": exe_id.sha256, "argv_sha256": hashlib.sha256(raw_argv).hexdigest(),
        "cwd_sha256": hashlib.sha256(str(tmp).encode()).hexdigest(),
        "listener_inode": None, "listener_identity": f"127.0.0.1:8080:{pid}",
        "listener_source": "lsof:TCP:LISTEN:pid", "workers": [],
        "model_binding": {"engine": family, "path": str(model_dir), "device": model_dir.stat().st_dev, "inode": model_dir.stat().st_ino, "source": "verified_startup_directory_identity"},
    }
    binding = {"schema_version": 3, "definition": "local-engine-binding.v1", "installation_sha256": rt_id.sha256, "service": svc}
    bp = tmp / f"binding-{idx}.json"
    bp.write_bytes(json_bytes(binding))
    bp_id = hash_file(bp)
    cfg["endpoint"].update(server_pid=pid, process_start_ticks=ticks, binding_path=str(bp), binding_sha256=bp_id.sha256)
    j = TrialJournal(runs_dir, plan, tid, cfg, bnd, run_id=rid, scoring_context=sc)
    try:
        j.observe("service_binding", {
            "effective_endpoint": cfg["endpoint"],
            "previous_run_id": prev_run_id if (eligible or idx != 2) else "wrong-prev",
        }, stage="prepare")
        if family == "mlx-lm":
            ver_doc = {"version": "0.22.0", "local_engine_protocol": "mlx-lm-formal.v1", "synthetic": False, "max_model_len": cfg["conditions"]["context_size"]}
            eps = {
                "/v1/models": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"data": [{"id": served}]})},
                "/version": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps(ver_doc)},
            }
            parsed_svc = parse_service(family, ver_doc, cfg)
        else:
            ver_doc = {"status": "ok", "version": "0.2.15", "active_requests": 0, "waiting_requests": 0, "models_loading": 0}
            h_doc = {"status": "healthy", "pid": pid}
            eps = {
                "/v1/models": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"data": [{"id": served}]})},
                "/health": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps(h_doc)},
                "/api/status": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps(ver_doc)},
                "/v1/models/status": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"models": [{"id": served, "model_path": str(model_dir)}]})},
            }
            parsed_svc = parse_service(family, ver_doc, cfg, health=h_doc, expected_pid=pid)
        engine_obs = {
            "definition": "local-engine-observation.v1", "family": family, "mode": "native",
            "engine": "local_openai_v1", "generation": "/v1/chat/completions", "endpoints": eps,
            "request_id_scope": "client_only",
            "native_cancel": {"value": None, "missing_reason": "native_cancel_unavailable"},
            "process_evidence": "local_binding",
        }
        j.observe("engine_capabilities", engine_obs, stage="pre_idle")
        j.observe("service_properties", {"service": parsed_svc, "observation": engine_obs}, stage="pre_idle")
        env_snap = {
            "platform": "Darwin", "architecture": "arm64", "cpu_model": "M3", "kernel": "23.0",
            "ac_online": True, "profile": "normal", "logical_cpus": 8, "memory_total_bytes": 16000000000,
            "macos_power_policy": {"source": "macos.iokit.power-policy.v1", "ac_online": True, "low_power_mode": 0, "power_mode": 0, "power_mode_supported": True},
            "swap_pages": {"pswpin": 0, "pswpout": 0},
        }
        j.observe("environment", env_snap, stage="start")
        j.observe("environment", env_snap, stage="end")
        j.observe("identity", {
            "verification": "verified",
            "local_engine": {"runtime": runtime, "binding": binding},
            "files": [{"path": f.path, "sha256": f.sha256, "size": f.size} for f in (exe_id, rt_id, tmpl_id, bp_id)],
        }, stage="finalizing")
        req_id = f"{rid}:formal:1"
        body = request_body(cfg, case["prompt"], stream=False)
        j.prepare_request(req_id, "formal", 1, body)
        req_started_body = {
            "model": body["model"], "stream": body["stream"],
            "generation": cfg["generation"], "messages_sha256": digest(body["messages"]),
        }
        t0 = 1_000_000_000 + idx * 1_000_000_000
        t_first = t0 + 40_000_000
        t_end = t0 + (50 + (idx % 2) * 15) * 1_000_000
        if family == "mlx-lm":
            raw_m = "engine_fit:num_requests_running 0\nengine_fit:num_requests_waiting 0\nengine_fit:poisoned 0\n"
            q_obs = parse_queue(family, served, raw_m, None)
            q_signals = {
                "/metrics": {"available": True, "status_code": 200, "missing_reason": None, "body": raw_m},
                "queue_snapshot": {
                    "definition": "local-engine-queue.v1", "family": family, "served_model": served,
                    "binding": svc, "source": "/metrics", "raw_metrics": raw_m,
                    "observation": q_obs, "client_uncertain": False, "missing_reason": None,
                },
            }
        else:
            q_obs = parse_queue(family, served, None, ver_doc)
            q_signals = {
                "/api/status": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps(ver_doc)},
                "queue_snapshot": {
                    "definition": "local-engine-queue.v1", "family": family, "served_model": served,
                    "binding": svc, "source": "/api/status", "raw_metrics": None,
                    "observation": q_obs, "client_uncertain": False, "missing_reason": None,
                },
            }
        native_idle = {"scope": "native_endpoints", "missing_reason": "native_lifecycle_unavailable", "signals": q_signals, "cancellation": None}
        j.event("native_observed", "formal", None, native_idle, monotonic_ns=t0 - 10_000_000)
        j.event("request_started", "formal", req_id, {"case_id": cid, "plan_index": 0, "attempt": 1, "body": req_started_body}, monotonic_ns=t0)
        wire_resp = json.dumps({
            "choices": [{"index": 0, "message": {"content": "ok"}, "finish_reason": "stop"}],
            "usage": {"prompt_tokens": 5, "completion_tokens": 4, "total_tokens": 9, "prompt_tokens_details": {"cached_tokens": 0}, "completion_tokens_details": {"reasoning_tokens": 0}},
        })
        client_id = f"{idx+1:032x}"
        j.event("native_wire", "formal", req_id, {"client_request_id": client_id, "text": wire_resp}, monotonic_ns=t_first)
        j.event("lab_usage", "formal", req_id, {
            "prompt_tokens": 5, "completion_tokens": 4, "cached_tokens": 0, "reasoning_tokens": 0,
            "usage_missing_reasons": dict.fromkeys(("prompt_tokens", "completion_tokens", "cached_tokens", "reasoning_tokens"), None),
        }, monotonic_ns=t_first)
        j.event("content", "formal", req_id, {"text": "ok"}, monotonic_ns=t_first)
        j.event("usage", "formal", req_id, {"completion_tokens": 4, "prompt_tokens": 5, "source": "endpoint.usage", "scope": "completion_tokens"}, monotonic_ns=t_first + 1_000_000)
        j.event("finish", "formal", req_id, {"raw_finish_reason": "stop"}, monotonic_ns=t_first + 2_000_000)
        j.event("protocol_end", "formal", req_id, {}, monotonic_ns=t_first + 3_000_000)
        j.event("request_finished", "formal", req_id, {
            "execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False,
            "error_category": None, "protocol_complete": True,
            "t_send_ns": t0, "t_first_content_ns": t_first, "t_first_answer_ns": t_first, "t_terminal_ns": t_end,
            "content": "ok", "reasoning": "", "completion_tokens": 4,
            "token_source": "endpoint.usage", "token_scope": "completion_tokens",
        }, monotonic_ns=t_end)
        j.observe("native_clean_receipt", {
            "run_id": rid, "request_id": req_id, "client_request_id": client_id,
            "dirty_token": f"{idx+1:032x}", "completion_scope": "client_http",
            "basis": "validated_http_response_and_closed_context",
            "finish_reason": "stop", "missing_reason": "native_lifecycle_unavailable",
        }, stage="client_complete", key=req_id)
        j.event("native_observed", "formal", req_id, native_idle, monotonic_ns=t_end + 2_000_000)
        sc_res = sc.score(cid, "ok", bnd["answer_policy"], finish_reason="stop")
        j.event("score", "scoring", req_id, sc_res, monotonic_ns=t_end + 5_000_000)
        j.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=t_end + 10_000_000)
        j.seal({"engine_observation": engine_obs})
    finally:
        j.close()
    prev_run_id = rid

print(json.dumps({"plan": str(plan_dir / "plan.json"), "batch": str(batch)}))
`
	flag := "0"
	if eligible {
		flag = "1"
	}
	// Pass args via stdin JSON since runPython takes stdin
	wrapper := "import json, sys\nargs = json.loads(sys.stdin.read())\nsys.argv = ['prog', args['tmp'], args['flag']]\n" + script
	stdin, _ := json.Marshal(map[string]string{"tmp": tmp, "flag": flag})
	out := runPython(t, wrapper, stdin)
	var paths map[string]string
	if err := json.Unmarshal(out, &paths); err != nil {
		t.Fatalf("parse python fixture paths: %v\nraw: %s", err, string(out))
	}
	return paths["plan"], paths["batch"]
}

package main

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func buildCompareVerifyFixtures(t *testing.T, root, goBin string, env []string) map[string]string {
	t.Helper()
	runJSON := func(script, dir string) map[string]string {
		out := map[string]string{}
		if err := json.Unmarshal(runPyScript(t, root, script, dir), &out); err != nil {
			t.Fatalf("parse fixture: %v", err)
		}
		return out
	}
	base := canonicalTempDir(t)
	fx := runJSON(compareVerifyFixturePy, base)
	fx["base"] = base
	fx["rep_batch"] = runJSON(speedVerifyFixturePy, canonicalTempDir(t))["complete"]
	pub := runJSON(publicCLIFixturePy, canonicalTempDir(t))
	fx["pub_run"], fx["pub_ok"], fx["pub_bad"] = pub["sealed_run"], pub["matching_config"], pub["mismatch_config"]
	fx["pub_pkg"] = filepath.Join(base, "pub_pkg")
	if code, _, stderr := runCLI(t, root, env, goBin, "public", "package", "--run", fx["pub_run"], "--out", fx["pub_pkg"]); code != 0 {
		t.Fatalf("public package setup (%d): %s", code, stderr)
	}
	return fx
}

const compareVerifyFixturePy = `
import json, sys
from copy import deepcopy as dc
from pathlib import Path
from inferyard import SCHEMA_VERSION as SV
from inferyard._io import sha256_bytes as s256
from inferyard.analysis.ledger import read_trial
from inferyard.analysis.scoring import ScoringContext
from inferyard.bundles.registry import bundle_bytes as bb
from inferyard.config.comparison_plan import freeze as fcmp
from inferyard.config.loader import load_config
from inferyard.config.local_engines.launch import startup
from inferyard.config.single_plan import compile_single_plan
from inferyard.config.toml_writer import render
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import json_bytes as jb
from inferyard.evidence.journal import TrialJournal as TJ
from inferyard.evidence.storage import sha256_file as sf
from inferyard.extensions.extension_evidence import save_packet
from inferyard.platforms.identity import hash_file as hf
from inferyard.provenance import tool_source_hash
from inferyard.runtime.overhead_binding import ORDER, assess_overhead, freeze_protocol
from inferyard.runtime.overhead_runner import request_projection

base = Path(sys.argv[1]).resolve()
sv = lambda **k: {"schema_version": SV, **k}
wj = lambda p, d: p.write_bytes(jb(d))
base_cfg = load_config(Path("cli/tests/fixtures/config/valid.toml")).config.to_dict()
cfg = dc(base_cfg)
cfg["schema_version"], cfg["telemetry"]["interval_ms"] = SV, 100
cfg["conditions"].update(cache_policy="disabled", model_loaded=True, require_epp_match=False)
cfg["generation"]["seed_support"] = "supported"
core = json.loads(bb("zh-core").decode())
c0 = dc(next(c for c in core["cases"] if c["category"] == "qa"))
bnd = {**dc(core), "schema_version": SV, "cases": [c0]}
cfg["bundle"]["version"] = bnd["version"]
ENV = {"platform": "Linux", "architecture": "x86_64", "kernel": "6.8", "cpu_model": "CPU", "logical_cpus": 4, "memory_total_bytes": 16*1024**3, "ac_online": True, "profile": "balanced", "governor": "powersave", "epp": "balance_performance", "swap_pages": {"pswpin": 0, "pswpout": 0}}
ov_plan = compile_single_plan(cfg, bnd); tid = ov_plan["trials"][0]["trial_id"]

def mk_t(parent, rid, t0, dur, coll, smp):
    st = TJ(parent, ov_plan, tid, cfg, bnd, run_id=rid, execution_mode="single", scoring_context=ScoringContext())
    ep = cfg["endpoint"]
    for k, v, g in (("environment", dc(ENV), "start"), ("environment", dc(ENV), "end"), ("service_properties", {"build_info": PRISM_BUILD, "total_slots": 1}, "post_idle"), ("identity", {"verification": "verified", "runtime_library_hashes": {"lib": "a"*64}}, "post_probe"), ("collector", sv(collector=coll, sensors={"sources": []}, interval_ms=100), "prepare")): st.observe(k, v, stage=g)
    rq, ans, s, e = f"{rid}:formal:1", c0["reference_answer"], t0, t0 + dur
    body = {"model": cfg["model"]["display_name"], "messages": [{"role": "user", "content": c0["prompt"]}], "stream": True, "generation": cfg["generation"]}
    st.prepare_request(rq, "formal", 1, body)
    t1, us = s + 2*10**6, "endpoint.usage"
    for et, d, ns in (
        ("request_started", {"case_id": c0["case_id"], "plan_index": 0, "attempt": 1, "body": body}, s-1),
        ("content", {"text": ans}, t1),
        ("usage", {"completion_tokens": 20, "prompt_tokens": 30, "source": us, "scope": "completion_tokens"}, e-2*10**5),
        ("finish", {"raw_finish_reason": "stop"}, e-10**5), ("protocol_end", {}, e),
        ("request_finished", {"execution_state": "completed", "raw_finish_reason": "stop", "budget_exhausted": False, "error_category": None, "protocol_complete": True, "t_send_ns": s, "t_first_content_ns": t1, "t_first_answer_ns": t1, "t_terminal_ns": e, "content": ans, "reasoning": "", "completion_tokens": 20, "token_source": us, "token_scope": "completion_tokens"}, e),
    ): st.event(et, "formal", rq, d, monotonic_ns=ns)
    if smp: st.sample({"phase": "formal", "request_id": rq, "metric_name": "service_rss", "value": 512*1024**2, "unit": "bytes", "source": "fx", "read_started_ns": s+5*10**5, "read_finished_ns": s+6*10**5, "server_pid": ep["server_pid"], "process_start_ticks": ep["process_start_ticks"], "missing_reason": None})
    st.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=e+10**7)
    st.seal(); st.close(); return st.path, e + 2*10**7

def mk_ov(out, tol, on_dur, cur):
    out.mkdir(); pr = freeze_protocol(case_ids=[c0["case_id"]], interval_ms=100, tolerance_ratio=tol, max_wall_seconds=60.0, config_sha256=s256(jb(cfg)), bundle_sha256=s256(jb(bnd)), tool_source_sha256=tool_source_hash())
    wj(out/"protocol.json", pr); ts = []
    for i, m in enumerate(ORDER):
        on = m == "on"; ad, cur = mk_t(out/f"{i+1:02}-{m}", f"{out.name}-{i+1}", cur, on_dur if on else 5*10**7, "linux-resource.v2" if on else "resource_off", on)
        td = read_trial(ad); ts.append({"mode": m, "protocol_sha256": pr["protocol_sha256"], "run_id": td["run"]["run_id"], "completed": True, "path": str(ad.relative_to(out)), "manifest_sha256": sf(ad/"manifest.json"), "requests": [request_projection(r) for r in td["requests"]]})
    wj(out/"trials.json", ts); res = assess_overhead(pr, ts); res.update(execution_exit_code=0, elapsed_seconds=1.0, performance_comparison_eligible=False)
    wj(out/"result.json", res); return out, cur

ov_ok, cur = mk_ov(base/"ov_ok", 0.2, 51_000_000, 10**10)
ov_fail, cur = mk_ov(base/"ov_fail", 0.01, 65_000_000, cur)
ov_t, _ = mk_t(base/"ov_t", "ov-t", cur, 5*10**7, "linux-resource.v2", True)

ep = base/"ev2"; ep.mkdir(); eb = json.loads(bb("zh-smoke").decode()); eb["cases"] = eb["cases"][:1]
ebp = ep/"b.json"; wj(ebp, eb); md = ep/"m"; md.mkdir(); (md/"config.json").write_text("{}")
tp = md/"t.jinja"; tp.write_text("{{messages}}"); t_id, penv, ep_s = hf(tp), {"PYTHONDONTWRITEBYTECODE": "1"}, str(ep)
for k in ("threads", "threads_batch", "slots"): base_cfg["conditions"].pop(k, None)
base_cfg.update(definition="local-engine-config.v1", bundle={"path": str(ebp), "version": eb["version"]}, generation={"temperature": 0, "max_tokens": 16}, safety={"interval_seconds": 0.5, "check_environment": True})
base_cfg["conditions"].update(cache_policy="unknown", ac_online=True, model_loaded=True); base_cfg["execution"].update(require_fresh_process=True, warmup_count=0)
base_cfg["model"] = {"display_name": "L", "repo": "local", "revision": "f", "kind": "directory", "local_path": str(md), "packing": "4bit", "template_path": str(tp), "template_sha256": t_id.sha256}
def mk_ec(side, fam):
    rd = ep/f"r-{fam}"; rd.mkdir(); ex = rd/"s"; ex.write_bytes(fam.encode()); e_id = hf(ex)
    ec = dc(base_cfg); args, _ = startup({"family": fam, "executable": str(ex), "working_directory": ep_s}, md, md.name, ec["conditions"]["context_size"], 8080)
    decl = sv(definition="local-engine-installation.v1", family=fam, executable=str(ex), working_directory=ep_s, runtime_roots=[str(rd)], environment=penv)
    rp = ep/f"rt-{fam}.json"; wj(rp, sv(definition="local-engine-runtime.v1", installation=decl, python=None, roots=[{"path": str(ex.resolve()), "entries": [{"path": ex.name, "sha256": e_id.sha256, "size": e_id.size, "symlink": None}]}], unresolved_libraries=[])); r_id = hf(rp)
    ec["engine"] = {"adapter": "local_openai_v1", "family": fam, "backend": "metal", "installation_path": str(rp), "installation_sha256": r_id.sha256, "startup_args": args, "working_directory": ep_s, "environment": penv, "served_model": md.name}
    p = ep/f"{side}.toml"; p.write_text(render(ec), encoding="utf-8"); return p
e_pd = ep/"plan"; e_pl = fcmp((mk_ec("l", "mlx-lm"),), (mk_ec("r", "omlx"),), (str(ebp),), experiment_id="exp-e", destination=e_pd)
e_b = ep/"batch"; (e_b/"runs").mkdir(parents=True); wj(e_b/"batch.json", sv(plan_sha256=e_pl["plan_sha256"], diagnostic=False, tool_source_sha256="9"*64))

efb = sv(definition="engine_fit_plan.v1", model={"path": "/m/q", "files": [{"path": "config.json", "size": 128, "mtime_ns": 1700000000000000000}]}, host={"platform": "Linux", "sha256": "a"*64}, engines=["vllm"], cases=[{"id": "c1", "prompt": "1+1?"}], parameters={"max_tokens": 64, "temperature": 0, "repetitions": 1, "request_timeout_seconds": 30, "min_free_memory_bytes": 256*1024*1024, "min_free_disk_bytes": 256*1024*1024}, request_count=1, max_request_wall_seconds=30)
efp = {**efb, "plan_id": digest(efb)}; ef_pf = base/"ef.json"; wj(ef_pf, efp)
ef_pd = base/"ef_pd"; ef_pd.mkdir(); wj(ef_pd/"plan.json", efp)
efr = [{"request_id": "r000001", "case_id": "c1", "status": "completed", "reason": None, "response": {"text": "2", "finish_reason": "stop", "elapsed_ms": 50.0, "first_content_ms": 10.0, "prompt_tokens": 5, "completion_tokens": 2, "usage_missing_reason": None}}]
idle = {"idle": True, "source": "/metrics", "values": [{"metric": f"vllm:num_requests_{k}", "labels": {"model_name": "m"}, "value": 0} for k in ("running", "waiting")]}
cnt = {"planned": 1, "completed": 1, "failed": 0, "invalid": 0, "cancelled": 0, "not_executed": 0}
ef_run = sv(definition="engine_fit_run.v1", run_id="ef1", plan_id=efp["plan_id"], engine="vllm", diagnostic=True, performance_comparison_qualified=False, completeness="complete", stop_reason=None, binding={"pid": 42, "start_ticks": 99, "origin": "http://127.0.0.1:8080", "address": "127.0.0.1", "port": 8080, "executable_sha256": "b"*64, "argv_sha256": "c"*64, "listener_inode": "123", "model_binding": {"engine": "vllm", "path": "/m/q", "device": 1, "inode": 2, "source": "verified_startup_directory_identity"}}, service={"engine": "vllm", "version": "1.0", "served_model": "q", "version_source": "/version", "measurement_source_sha256": "e"*64, "idle_before": idle}, resources=[{"phase": "before_run", "memory_available_bytes": 6*10**9, "process_tree_rss_bytes": 9*10**8, "process_tree_cpu_seconds": 0.5, "process_count": 1, "scope": {"collector": "psutil", "pid": 42}, "missing_reasons": {}, "temperature_samples": [], "temperature_missing_reason": "unavailable", "idle": idle, "disk_free_bytes": 4*10**10}], counts=cnt, limitations=["diagnostic_only_no_performance_qualification"])
def seal_ef(d, mdef):
    d.mkdir(); bl = {"plan.json": jb(efp), "run.json": jb(ef_run), "requests.json": jb(efr)}
    if mdef.endswith(".v2"): bl["report.html"] = b"<html/>\n"
    for k, v in bl.items(): (d/k).write_bytes(v)
    wj(d/"manifest.json", sv(definition=mdef, kind="run", files={k: s256(v) for k, v in bl.items()}))
ef_s, ef_l = base/"ef_s", base/"ef_l"; seal_ef(ef_s, "engine_fit_manifest.v3"); seal_ef(ef_l, "engine_fit_manifest.v2")
ef_ck = base/"ef_ck"; ef_ck.mkdir(); wj(ef_ck/"plan.json", efp)
wj(ef_ck/"checkpoint.json", {"definition": "engine_fit_checkpoint.v1", "run": {**dc(ef_run), "completeness": "incomplete", "stop_reason": "run_in_progress", "counts": {**cnt, "completed": 0, "not_executed": 1}}})
wj(ef_ck/"requests.json", [{"request_id": "r000001", "case_id": "c1", "status": "not_executed", "reason": "not_started", "response": None}])
ext_c, _ = save_packet(base/"ext_c", {"spec": sv(definition="closed_concurrency.v1", case_ids=["a"], concurrency=1, server_slots=2, timeout_seconds=1, drain_timeout_seconds=0.1, max_wall_seconds=3, latency_limit_ms=100, require_quality=True, max_dispatch_delay_ns=10**9, max_client_cpu_fraction=0.5), "rows": [dict(case_id="a", request_id="a", slot_id=0, send_ns=1, end_ns=101, drain_end_ns=101, state="completed", protocol_complete=True, quality_pass=True, idle_confirmed=True, dispatch_delay_ns=1)], "evidence_kind": "fixture"})
print(json.dumps({k: str(v) for k, v in dict(ev2_p=e_pd/"plan.json", ev2_b=e_b, ev2_d=ep, ef_pf=ef_pf, ef_pd=ef_pd, ef_s=ef_s, ef_ck=ef_ck, ef_l=ef_l, ov=ov_ok, ov_f=ov_fail, ov_t=ov_t, ext=ext_c).items()}))
`

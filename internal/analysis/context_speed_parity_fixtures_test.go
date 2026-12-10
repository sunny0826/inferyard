package analysis

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runPyCLI(t *testing.T, script string, args ...string) []byte {
	t.Helper()
	root := repoRoot(t)
	cliDir := filepath.Join(root, "cli")
	var pyBin string
	for _, c := range []string{filepath.Join(cliDir, ".venv", "bin", "python"), filepath.Join(cliDir, ".venv", "Scripts", "python.exe")} {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			pyBin = c
			break
		}
	}
	var cmd *exec.Cmd
	if pyBin != "" {
		cmd = exec.Command(pyBin, append([]string{"-B", "-c", script}, args...)...)
	} else {
		cmd = exec.Command("uv", append([]string{"run", "--project", cliDir, "--frozen", "python", "-B", "-c", script}, args...)...)
	}
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "PYTHONPATH="+filepath.Join(cliDir, "src"), "INFERYARD_NO_DAEMON=1")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("python helper failed: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	return stdout.Bytes()
}

const buildBatchesPy = `
import hashlib, json, shutil, sys
from copy import deepcopy
from pathlib import Path
from inferyard import SCHEMA_VERSION as SV
from inferyard.adapters.requests import request_body
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.config.context_speed_plan import experiment_for
from inferyard.config.loader import load_config
from inferyard.config.planning import write_plan
from inferyard.config.single_plan import compile_single_plan
from inferyard.contracts.context_speed_profile import GENERATION
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.validation import json_bytes as jb
from inferyard.evidence.journal import TrialJournal as TJ
from inferyard.evidence.reference import messages_sha256
from inferyard.runtime.batch_state import open_batch

base = Path(sys.argv[1]).resolve()
lb = load_config(Path("cli/tests/fixtures/config/valid.toml"))
tpl = "fixture-template"
t_sha, b_sha, s_sha = hashlib.sha256(tpl.encode()).hexdigest(), "1" * 64, "2" * 64

def freeze(exp, cfg, bnd, stg, pdir, sdir):
    c = deepcopy(cfg); c["bundle"]["path"] = "b.json"
    cr, br = jb(c), jb(bnd)
    stg.mkdir(parents=True, exist_ok=True)
    (stg / "c.json").write_bytes(cr); (stg / "b.json").write_bytes(br)
    exp["workloads"][0]["config"] = {"path": "c.json", "sha256": hashlib.sha256(cr).hexdigest()}
    exp["workloads"][0]["bundle"] = {"path": "b.json", "sha256": hashlib.sha256(br).hexdigest()}
    ef = stg / "e.json"; ef.write_bytes(jb(exp))
    write_plan(ef, pdir, source_directory=sdir)
    return pdir / "plan.json"

def mk_run(bdir, plan, loaded, idx, *, seal=True, cn=0, pms=400.0, dms=500.0):
    cfg, bnd = loaded.config.to_dict(), loaded.bundle.to_dict()
    tid, rid = plan["trials"][idx]["trial_id"], f"speed-run-{idx}"
    case = next(c for c in bnd["cases"] if c["case_id"] == "context-speed-64k")
    st = TJ(bdir / "runs", plan, tid, cfg, bnd, run_id=rid, execution_mode="experiment",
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
        ("engine_timings", "formal", capture_timings({"cache_n": cn, "prompt_n": 100 - cn, "predicted_n": 256, "prompt_ms": pms, "predicted_ms": dms}, final=True), t1 - 1),
        ("protocol_end", "formal", {}, t1),
        ("request_finished", "formal", {"execution_state": "completed", "raw_finish_reason": "length", "budget_exhausted": True, "error_category": None, "protocol_complete": True, "t_send_ns": t0, "t_first_content_ns": t0 + 2, "t_first_answer_ns": t0 + 2, "t_terminal_ns": t1, "content": "ok", "reasoning": "", "completion_tokens": 256, "token_source": "endpoint.usage", "token_scope": "completion_tokens"}, t1),
        ("score", "scoring", score_case(case, "ok", bnd["answer_policy"]), t1 + 1),
        ("idle_observed", "formal", {"state": "idle", "source": "/slots:is_processing"}, t1 + 2),
    ): st.event(et, ph, rq, d, monotonic_ns=ns)
    st.sample({"phase": "formal", "request_id": rq, "metric_name": "system_mem_available", "value": 8 * 1024**3, "unit": "bytes", "source": "fixture", "read_started_ns": t0 + 10, "read_finished_ns": t0 + 11, "server_pid": None, "process_start_ticks": None, "missing_reason": None})
    st.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=t1 + 10**9)
    if seal: st.seal()
    st.close()

w = base / "w"; w.mkdir()
c = lb.config.to_dict(); c.update(schema_version=SV, generation=deepcopy(GENERATION))
c["model"].update(template_sha256=t_sha, display_name="parity-speed-model")
c["engine"].update(binary_sha256=b_sha, startup_args=["--no-cache-prompt", "--no-cache-idle-slots", "--cache-ram", "0", "-m", c["model"]["local_path"], "-c", "65536", "-np", "1", "--reasoning", "off"])
c["conditions"].update(context_size=65536, slots=1, cache_policy="disabled", model_loaded=True)
c["execution"].update(repeats=1, concurrency=1, warmup_count=0, order="fixed", timeout_seconds=3)
c["output"]["root"] = str(w)
sb = w / "b.json"; sb.write_bytes(Path("benchmarks/bundles/zh-context-speed.json").read_bytes())
c["bundle"] = {"path": str(sb), "version": "2026.10.1"}
bnd = json.loads(sb.read_text(encoding="utf-8"))
sp = freeze(experiment_for(c, bnd), c, bnd, w / "s", base / "sp", w)

def mk(name, n, *, seal_last=True, gap=False):
    b = base / name
    p, lm = open_batch(b, sp, False, source_identity=s_sha)
    wid = p["experiment"]["workloads"][0]["workload_id"]
    ps, ds = [380.0, 400.0, 420.0, 410.0, 390.0], [480.0, 500.0, 520.0, 510.0, 490.0]
    for i in range(n): mk_run(b, p, lm[wid], i, seal=(seal_last or i < n - 1), cn=(20 if gap and i == 0 else 0), pms=ps[i], dms=ds[i])
    return b

comp, part, unseal, gaps = mk("complete", 5), mk("partial", 2), mk("unsealed", 5, seal_last=False), mk("gaps", 5, gap=True)
corr = base / "corrupt"; shutil.copytree(comp, corr); (corr / "runs/speed-run-0/events.jsonl").write_text("bad\n")
unsup = base / "unsupported"; shutil.copytree(comp, unsup)
m = json.loads((unsup / "batch.json").read_text()); m["schema_version"] = 2; (unsup / "batch.json").write_bytes(jb(m))

ow = base / "ow"; ow.mkdir()
oc = lb.config.to_dict(); oc["schema_version"] = SV; oc["generation"]["seed_support"] = "supported"
oc["conditions"].update(cache_policy="disabled", model_loaded=True); oc["output"]["root"] = str(ow)
ob = lb.bundle.to_dict(); ob["schema_version"] = SV; ob["cases"] = [deepcopy(ob["cases"][0])]
op = freeze(compile_single_plan(oc, ob)["experiment"], oc, ob, ow, base / "op", ow)
ns = base / "non_speed"
opl, olm = open_batch(ns, op, False, source_identity=s_sha)
owid = opl["experiment"]["workloads"][0]["workload_id"]
oc2, ob2 = olm[owid].config.to_dict(), olm[owid].bundle.to_dict()
ost = TJ(ns / "runs", opl, opl["trials"][0]["trial_id"], oc2, ob2, run_id="ord-run-0", execution_mode="experiment",
    scoring_context=ScoringContext(), configuration_source={"media_type": "application/json", "data": jb(oc2), "missing_reason": None})
ost.observe("service_binding", {"schema_version": SV, "source": "frozen_configuration", "previous_endpoint": oc2["endpoint"], "effective_endpoint": oc2["endpoint"]}, stage="prepare")
ost.event("run_stopped", "finalizing", None, {"reason": "plan_finished"}, monotonic_ns=10**9); ost.seal(); ost.close()

diag = mk("diag", 1)
(diag / "runs/stray.txt").write_text("x")
shutil.copytree(diag / "runs/speed-run-0", diag / "runs/zz-dup")
bad = diag / "runs/zz-broken"; shutil.copytree(diag / "runs/speed-run-0", bad); (bad / "events.jsonl").write_text("bad\n")
print(json.dumps({k: str(v) for k, v in dict(complete=comp, partial=part, unsealed=unseal, gaps=gaps, corrupt=corr, unsupported=unsup, non_speed=ns, diag=diag).items()}))
`

const oraclePy = `
import io, json, sys
from contextlib import redirect_stdout
from pathlib import Path
from inferyard.cli import main
from inferyard.config.plan_inputs import read_frozen_plan
from inferyard.contracts.validation import json_bytes
from inferyard.runtime.history_read import history_diagnostics

mode, target = sys.argv[1], sys.argv[2]
if mode == "diag":
    root = Path(target).resolve()
    plan, loaded = read_frozen_plan(root / "frozen-plan" / "plan.json")
    runs, diags = history_diagnostics(root, plan, loaded)
    out = {
        "runs": [{"run_id": r["run"]["run_id"], "trial_id": r["run"]["trial_id"], "service_binding": r["service_binding"], "service_binding_sealed": r["service_binding_sealed"]} for r in runs],
        "diagnostics": diags,
    }
    sys.stdout.buffer.write(json_bytes(out))
else:
    argv = ["speed-results", "--batch", target] if mode == "speed" else ["verify", "--path", target]
    buf = io.StringIO()
    with redirect_stdout(buf):
        code = main(argv)
    sys.stdout.buffer.write(json_bytes({"exit_code": code, "payload": json.loads(buf.getvalue())}))
`

func buildParityBatches(t *testing.T) map[string]string {
	t.Helper()
	var dirs map[string]string
	if err := json.Unmarshal(runPyCLI(t, buildBatchesPy, t.TempDir()), &dirs); err != nil {
		t.Fatalf("parse fixture dirs: %v", err)
	}
	return dirs
}

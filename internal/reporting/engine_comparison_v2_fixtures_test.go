package reporting

import (
	"encoding/json"
	"testing"
)

type engineV2Fixtures struct {
	EligiblePlan  string `json:"eligible_plan"`
	EligibleBatch string `json:"eligible_batch"`
	BlockedPlan   string `json:"blocked_plan"`
	BlockedBatch  string `json:"blocked_batch"`
}

const pyEngineV2SetupPart = `
import hashlib, json, sys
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

root = Path(sys.argv[1]).resolve()

def build_v2_case(name, eligible):
    tmp = root / name
    tmp.mkdir(parents=True)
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
    def write_cfg(side_name, family):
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
        p = tmp / f"{side_name}.toml"
        p.write_text(render(cfg), encoding="utf-8")
        return p

    left_cfg = write_cfg("left", "mlx-lm")
    right_cfg = write_cfg("right", "omlx")
    plan_dir = tmp / "plan"
    plan = freeze((left_cfg,), (right_cfg,), (str(bundle_path),), experiment_id=f"exp-v2-{name}", destination=plan_dir)

    batch = tmp / "batch"
    runs_dir = batch / "runs"
    runs_dir.mkdir(parents=True)
    (batch / "batch.json").write_bytes(json_bytes({
        "schema_version": 3, "plan_sha256": plan["plan_sha256"],
        "diagnostic": False, "tool_source_sha256": "9" * 64,
    }))
    write_v2_trials(tmp, plan, plan_dir, runs_dir, bundle, case, cid, model_dir, tmpl_id, side_meta, eligible)
    return str(plan_dir / "plan.json"), str(batch)
`

func buildEngineV2Fixtures(t *testing.T) engineV2Fixtures {
	t.Helper()
	out := runPython(t, pyEngineV2SetupPart+"\n"+pyEngineV2TrialPart, nil, t.TempDir())
	var f engineV2Fixtures
	if err := json.Unmarshal(out, &f); err != nil {
		t.Fatalf("parse engine v2 fixtures: %v\nraw: %s", err, string(out))
	}
	return f
}

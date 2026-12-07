"""Installed preparation preserves authoritative packaged bundles without overwriting."""

import json
import platform
from pathlib import Path

import pytest

import inferyard.platforms.engine_fit as fit_mod
import inferyard.platforms.identity as identity_mod
from inferyard.cli import main
from inferyard.node.report_export import iter_job_run_dirs
from inferyard.platforms.device_preflight import discover_models
from tests.factories import sha256_hex, write_executable, write_gguf, write_json

ROOT = Path(__file__).parents[2]


def invoke(capsys, args):
    code = main(args)
    return code, json.loads(capsys.readouterr().out)


@pytest.mark.parametrize("name", ["zh-smoke", "zh-core", "zh-svg-pelican", "zh-context-speed"])
def test_init_preserves_authoritative_bytes_and_review(tmp_path, capsys, name):
    out = tmp_path / "中文 workspace"
    code, result = invoke(capsys, ["init", "--out", str(out), "--bundle", name])
    assert code == 0 and result["status"] == "prepared"
    assert result["evidence_dir"] is None and result["run_id"] is None
    source = (ROOT.parent / f"benchmarks/bundles/{name}.json").read_bytes()
    assert (out / f"bundles/{name}.json").read_bytes() == source
    assert result["details"]["bundle_sha256"] == sha256_hex(source)
    assert result["details"]["bundles"] == [
        {"bundle": name, "bundle_path": result["details"]["bundle_path"], "bundle_sha256": result["details"]["bundle_sha256"]}
    ]
    assert result["details"]["ready_to_run"] is False
    assert set(result["details"]["configs"]) == {"linux", "macos", "windows"}
    assert not list((out / "results").iterdir())
    code, again = invoke(capsys, ["init", "--out", str(out)])
    assert code == 2 and again["limitations"] == ["output_exists"]
    assert (out / f"bundles/{name}.json").read_bytes() == source


def test_config_create_batches_multiple_bundles_without_model_sha256(tmp_path, capsys, monkeypatch):
    ws = tmp_path / "ws"
    assert invoke(capsys, ["init", "--out", str(ws)])[0] == 0
    model = write_gguf(tmp_path / "models" / "Qwen3-Test.gguf", arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 4096)
    engine = write_executable(tmp_path / "engines" / "llama-server")

    hashed_paths: list[Path] = []
    real_hash = identity_mod.hash_file
    monkeypatch.setattr(identity_mod, "hash_file", lambda p, expected=None: (hashed_paths.append(Path(p).resolve()) or real_hash(p, expected)))

    bundle_names = ["zh-core", "zh-svg-pelican", "zh-smoke"]
    (ws / "bundles" / "zh-smoke.json").write_bytes((ROOT.parent / "benchmarks/bundles/zh-smoke.json").read_bytes())
    args = ["config", "create", "--engine", str(engine), "--model", str(model), "--results", str(ws / "results"), "--port", "48899"]
    for b in bundle_names:
        args.extend(["--bundle", b if b != "zh-smoke" else str(ws / "bundles" / f"{b}.json"), "--out", str(ws / "candidates" / b)])

    code, res = invoke(capsys, args)
    assert code == 0, res
    assert model.resolve() not in hashed_paths
    cands = res["details"]["candidates"]
    assert len(cands) == 3
    for idx, b in enumerate(bundle_names):
        expected_id = json.loads((ws / "bundles" / f"{b}.json").read_text(encoding="utf-8"))["bundle_id"]
        assert cands[idx]["bundle_id"] == expected_id
        assert cands[idx]["description"]["definition"] == "local-engine-description.v2"
        assert cands[idx]["description"]["family"] == "llama-cpp"
        assert "content_sha256" not in cands[idx]["description"]["assets"]["model"]
        assert Path(cands[idx]["candidate"]).is_file()


def test_bounded_model_discovery_and_engine_fit_skip_weight_hashing(tmp_path, capsys, monkeypatch):
    root = tmp_path / "models"
    valid_gguf = write_gguf(root / "sub" / "valid.gguf", arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 1024)
    for ignored in (root / "venv" / "ignored.gguf", root / ".hidden" / "ignored.gguf", root / "a/b/c/d/e/too_deep.gguf"):
        write_gguf(ignored, arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 1024)
    assert [Path(m["path"]).resolve() for m in discover_models([root])] == [valid_gguf.resolve()]

    monkeypatch.setattr(fit_mod, "stable_file_digest", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("unexpected weight hash")))
    monkeypatch.setattr(fit_mod, "host_identity", lambda: {"sha256": "a" * 64})
    plan_gguf = tmp_path / "plan-gguf"
    assert invoke(capsys, ["engine-fit", "plan", "--model", str(valid_gguf), "--out", str(plan_gguf)])[0] == 0
    saved_gguf = json.loads((plan_gguf / "plan.json").read_text(encoding="utf-8"))
    assert "sha256" not in saved_gguf["model"] and "sha256" not in saved_gguf["model"]["files"][0]
    assert isinstance(saved_gguf["model"]["files"][0]["mtime_ns"], int)

    dir_model = tmp_path / "dir-model"
    write_json(dir_model / "config.json", {"model_type": "qwen3"})
    (dir_model / "model.safetensors").write_bytes(b"0" * 2048)
    plan_dir = tmp_path / "plan-dir"
    assert invoke(capsys, ["engine-fit", "plan", "--model", str(dir_model), "--engines", "mlx-lm", "--out", str(plan_dir)])[0] == 0
    assert "sha256" not in json.loads((plan_dir / "plan.json").read_text(encoding="utf-8"))["model"]

    res_root = tmp_path / "results"
    for rel in ("run-1", "batch-1/runs/run-2", "deep/x/y/z"):
        write_json(res_root / rel / "inputs.json", {})
    assert iter_job_run_dirs(res_root) == [res_root / "batch-1" / "runs" / "run-2", res_root / "run-1"]


def test_config_create_with_explicit_preflight_resolves_registered_bundle_name(tmp_path, capsys, monkeypatch):
    if platform.system() != "Darwin" or platform.machine().lower() != "arm64":
        pytest.skip("Darwin arm64 preflight candidate path")

    monkeypatch.chdir(tmp_path)
    model = write_gguf(tmp_path / "models" / "Llama-Test.gguf", arch="llama", context_length=32768, chat_template="{{ messages }}", payload=b"0" * 1024)
    eng_dir = tmp_path / "engines"
    engine = write_executable(eng_dir / "llama-server", "#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")

    preflight_dir = tmp_path / "preflight" / "dev-1"
    code, _ = invoke(capsys, ["device-check", "--model", str(model), "--out", str(preflight_dir), "--json"])
    assert code in (0, 2)
    pf_path = preflight_dir / "device-preflight.json"
    if json.loads(pf_path.read_text(encoding="utf-8")).get("recommendation", {}).get("status") != "recommended":
        pytest.skip("host hardware blocked recommendation in device-check")

    cand_out = tmp_path / "cand-preflight"
    code, res = invoke(
        capsys,
        ["config", "create", "--preflight", str(pf_path), "--engine", str(engine), "--bundle", "zh-core", "--results", str(tmp_path / "results"), "--out", str(cand_out)],
    )
    assert code == 0, res
    assert (cand_out / "zh-core-v3.json").is_file() and (cand_out / "candidate.toml").is_file()

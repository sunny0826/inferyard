"""Installed preparation preserves authoritative packaged bundles without overwriting."""

import hashlib
import json
from pathlib import Path

import pytest

from inferyard.cli import main

ROOT = Path(__file__).parents[2]


def invoke(capsys, args):
    code = main(args)
    captured = capsys.readouterr()
    return code, json.loads(captured.out)


@pytest.mark.parametrize("name", ["zh-smoke", "zh-core", "zh-svg-pelican", "zh-context-speed"])
def test_init_preserves_authoritative_bytes_and_review(tmp_path, capsys, name):
    out = tmp_path / "中文 workspace"
    code, result = invoke(capsys, ["init", "--out", str(out), "--bundle", name])
    assert code == 0 and result["status"] == "prepared"
    assert result["evidence_dir"] is None and result["run_id"] is None
    source = (ROOT.parent / f"benchmarks/bundles/{name}.json").read_bytes()
    assert (out / f"bundles/{name}.json").read_bytes() == source
    assert result["details"]["bundle_sha256"] == hashlib.sha256(source).hexdigest()
    assert result["details"]["bundles"] == [
        {
            "bundle": name,
            "bundle_path": result["details"]["bundle_path"],
            "bundle_sha256": result["details"]["bundle_sha256"],
        }
    ]
    assert result["details"]["ready_to_run"] is False
    assert set(result["details"]["configs"]) == {"linux", "macos", "windows"}
    assert not list((out / "results").iterdir())
    code, again = invoke(capsys, ["init", "--out", str(out)])
    assert code == 2 and again["limitations"] == ["output_exists"]
    assert (out / f"bundles/{name}.json").read_bytes() == source


def test_config_create_batches_multiple_bundles_without_model_sha256(
    tmp_path, capsys, monkeypatch
):
    import struct

    import inferyard.platforms.identity as identity_mod

    ws = tmp_path / "ws"
    code, _ = invoke(capsys, ["init", "--out", str(ws)])
    assert code == 0

    meta = {"general.architecture": "qwen3", "tokenizer.chat_template": "{{ messages }}"}
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
    for key, val in meta.items():
        kb, vb = key.encode("utf-8"), val.encode("utf-8")
        parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
    parts.append(b"0" * 4096)
    model = tmp_path / "models" / "Qwen3-Test.gguf"
    model.parent.mkdir(parents=True, exist_ok=True)
    model.write_bytes(b"".join(parts))

    engine = tmp_path / "engines" / "llama-server"
    engine.parent.mkdir(parents=True, exist_ok=True)
    engine.write_bytes(b"#!/bin/sh\nexit 0\n")
    engine.chmod(0o755)

    hashed_paths: list[Path] = []
    real_hash = identity_mod.hash_file

    def tracked_hash(path: Path, expected: str | None = None):
        hashed_paths.append(Path(path).resolve())
        return real_hash(path, expected)

    monkeypatch.setattr(identity_mod, "hash_file", tracked_hash)

    bundle_names = ["zh-core", "zh-svg-pelican", "zh-smoke"]
    extra_bundle = ws / "bundles" / "zh-smoke.json"
    extra_bundle.write_bytes((ROOT.parent / "benchmarks/bundles/zh-smoke.json").read_bytes())

    args = [
        "config",
        "create",
        "--engine",
        str(engine),
        "--model",
        str(model),
        "--results",
        str(ws / "results"),
        "--port",
        "48899",
    ]
    for b in bundle_names:
        args.extend(
            [
                "--bundle",
                b if b != "zh-smoke" else str(ws / "bundles" / f"{b}.json"),
                "--out",
                str(ws / "candidates" / b),
            ]
        )

    code, res = invoke(capsys, args)
    assert code == 0, res
    assert model.resolve() not in hashed_paths
    cands = res["details"]["candidates"]
    assert len(cands) == 3
    for idx, b in enumerate(bundle_names):
        expected_id = json.loads((ws / "bundles" / f"{b}.json").read_text(encoding="utf-8"))[
            "bundle_id"
        ]
        assert cands[idx]["bundle_id"] == expected_id
        assert cands[idx]["description"]["definition"] == "local-engine-description.v2"
        assert cands[idx]["description"]["family"] == "llama-cpp"
        assert "content_sha256" not in cands[idx]["description"]["assets"]["model"]
        assert Path(cands[idx]["candidate"]).is_file()


def test_bounded_model_discovery_and_engine_fit_skip_weight_hashing(tmp_path, capsys, monkeypatch):
    import struct

    import inferyard.platforms.engine_fit as fit_mod
    from inferyard.node.report_export import iter_job_run_dirs
    from inferyard.platforms.device_preflight import discover_models

    def make_gguf(target: Path) -> None:
        meta = {"general.architecture": "qwen3", "tokenizer.chat_template": "{{ messages }}"}
        parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
        for k, v in meta.items():
            kb, vb = k.encode("utf-8"), v.encode("utf-8")
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
        parts.append(b"0" * 1024)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_bytes(b"".join(parts))

    root = tmp_path / "models"
    valid_gguf = root / "sub" / "valid.gguf"
    make_gguf(valid_gguf)
    make_gguf(root / "venv" / "ignored.gguf")
    make_gguf(root / ".hidden" / "ignored.gguf")
    make_gguf(root / "a" / "b" / "c" / "d" / "e" / "too_deep.gguf")

    discovered = discover_models([root])
    assert [Path(m["path"]).resolve() for m in discovered] == [valid_gguf.resolve()]

    monkeypatch.setattr(
        fit_mod,
        "stable_file_digest",
        lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("unexpected weight hash")),
    )
    monkeypatch.setattr(fit_mod, "host_identity", lambda: {"sha256": "a" * 64})
    plan_gguf = tmp_path / "plan-gguf"
    code, _ = invoke(
        capsys, ["engine-fit", "plan", "--model", str(valid_gguf), "--out", str(plan_gguf)]
    )
    assert code == 0
    saved_gguf = json.loads((plan_gguf / "plan.json").read_text(encoding="utf-8"))
    assert "sha256" not in saved_gguf["model"]
    assert "sha256" not in saved_gguf["model"]["files"][0]
    assert isinstance(saved_gguf["model"]["files"][0]["mtime_ns"], int)

    dir_model = tmp_path / "dir-model"
    dir_model.mkdir()
    (dir_model / "config.json").write_text('{"model_type":"qwen3"}', encoding="utf-8")
    (dir_model / "model.safetensors").write_bytes(b"0" * 2048)
    plan_dir = tmp_path / "plan-dir"
    code, _ = invoke(
        capsys,
        [
            "engine-fit",
            "plan",
            "--model",
            str(dir_model),
            "--engines",
            "mlx-lm",
            "--out",
            str(plan_dir),
        ],
    )
    assert code == 0
    saved_dir = json.loads((plan_dir / "plan.json").read_text(encoding="utf-8"))
    assert "sha256" not in saved_dir["model"]

    res_root = tmp_path / "results"
    (res_root / "run-1").mkdir(parents=True)
    (res_root / "run-1" / "inputs.json").write_text("{}", encoding="utf-8")
    (res_root / "batch-1" / "runs" / "run-2").mkdir(parents=True)
    (res_root / "batch-1" / "runs" / "run-2" / "inputs.json").write_text("{}", encoding="utf-8")
    (res_root / "deep" / "x" / "y" / "z").mkdir(parents=True)
    (res_root / "deep" / "x" / "y" / "z" / "inputs.json").write_text("{}", encoding="utf-8")
    assert iter_job_run_dirs(res_root) == [
        res_root / "batch-1" / "runs" / "run-2",
        res_root / "run-1",
    ]


def test_config_create_with_explicit_preflight_resolves_registered_bundle_name(
    tmp_path, capsys, monkeypatch
):
    import platform
    import struct

    if platform.system() != "Darwin" or platform.machine().lower() != "arm64":
        pytest.skip("Darwin arm64 preflight candidate path")

    monkeypatch.chdir(tmp_path)
    meta = {
        "general.architecture": "llama",
        "llama.context_length": 32768,
        "tokenizer.chat_template": "{{ messages }}",
    }
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
    for k, v in meta.items():
        kb = k.encode("utf-8")
        if isinstance(v, str):
            vb = v.encode("utf-8")
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
        else:
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<II", 4, v))
    parts.append(b"0" * 1024)
    model = tmp_path / "models" / "Llama-Test.gguf"
    model.parent.mkdir(parents=True, exist_ok=True)
    model.write_bytes(b"".join(parts))

    eng_dir = tmp_path / "engines"
    eng_dir.mkdir(parents=True, exist_ok=True)
    engine = eng_dir / "llama-server"
    engine.write_text("#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n", encoding="utf-8")
    engine.chmod(0o755)
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")

    preflight_dir = tmp_path / "preflight" / "dev-1"
    code, _ = invoke(
        capsys, ["device-check", "--model", str(model), "--out", str(preflight_dir), "--json"]
    )
    assert code in (0, 2)
    pf_path = preflight_dir / "device-preflight.json"
    pf_doc = json.loads(pf_path.read_text(encoding="utf-8"))
    if pf_doc.get("recommendation", {}).get("status") != "recommended":
        pytest.skip("host hardware blocked recommendation in device-check")

    cand_out = tmp_path / "cand-preflight"
    code, res = invoke(
        capsys,
        [
            "config",
            "create",
            "--preflight",
            str(pf_path),
            "--engine",
            str(engine),
            "--bundle",
            "zh-core",
            "--results",
            str(tmp_path / "results"),
            "--out",
            str(cand_out),
        ],
    )
    assert code == 0, res
    assert (cand_out / "zh-core-v2.json").is_file()
    assert (cand_out / "candidate.toml").is_file()

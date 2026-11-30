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
        args.extend(["--bundle", str(ws / "bundles" / f"{b}.json"), "--out", str(ws / "candidates" / b)])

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

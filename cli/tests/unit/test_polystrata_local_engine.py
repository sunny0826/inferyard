"""Unit tests for PolyStrata plaintext credential rejection and GGUF arch enforcement."""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from inferyard.config.loader import load_config
from inferyard.config.local_engines.candidate import create as create_candidate
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    candidate_request,
    create_polystrata_layout,
    patch_platform,
    write_built_installation,
    write_bundle,
    write_gguf,
    write_json,
)


def test_upstream_pack_config_credential_rejection_and_arch_enforcement(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setenv("HOME", str(tmp_path / "home"))
    patch_platform(monkeypatch, "Linux", "x86_64", ac_online=None)

    ps_root, exe, engine_bin, _ = create_polystrata_layout(
        tmp_path / "ps-linux", build_json={"backend": "cuda"}
    )
    inst_path = write_built_installation(tmp_path / "inst.json", "polystrata", exe)
    bundle = write_bundle(tmp_path / "bundle.json")

    def req(model_path: Path, tag: str, context_size: int | None = None):
        return candidate_request(
            installation=inst_path,
            model_path=model_path,
            bundle_path=bundle,
            out=tmp_path / f"cand-{tag}",
            output_root=tmp_path / f"res-{tag}",
            context_size=context_size,
            served_model="qwen36-local",
            model_repo="unsloth/Qwen3.6-35B-A3B-MTP-GGUF",
            max_tokens=512,
            timeout_seconds=600,
        )

    bad_gguf = write_gguf(
        tmp_path / "llama3.gguf", name="Llama-3-8B", arch="llama", chat_template="{{ messages }}"
    )
    bad_json = write_json(
        ps_root / "data" / "strata-llama.json",
        {"exe": str(engine_bin), "args": ["--model", str(bad_gguf), "--max-context", "8192"], "cwd": str(ps_root)},
    )
    for model, tag in ((bad_gguf, "bad-direct"), (bad_json, "bad-json")):
        with pytest.raises(PreparationError, match="polystrata_gguf_architecture_unsupported"):
            create_candidate(req(model, tag))

    good_gguf = write_gguf(
        tmp_path / "qwen36.gguf", name="Qwen3.6", arch="qwen35moe", chat_template="{{ messages }}"
    )
    for fname, extra, tag in (
        ("strata-secret.json", {"api_key": "synthetic-secret-token"}, "secret"),
        ("strata-mcp-secret.json", {"mcp_servers": {"remote": {"headers": {"Authorization": "Bearer secret"}}}}, "mcp-secret"),
    ):
        secret_json = write_json(
            ps_root / "data" / fname,
            {"exe": str(engine_bin), "args": ["--model", str(good_gguf), "--max-context", "32768"], "cwd": str(ps_root), **extra},
        )
        with pytest.raises(PreparationError, match="polystrata_plaintext_credential_rejected"):
            create_candidate(req(secret_json, tag, context_size=65536))

    pack_dir = tmp_path / "packs" / "iq2_xs"
    tok_dir = pack_dir / "tokenizer"
    write_json(tok_dir / "vocab.json", {})
    (tok_dir / "chat_template.jinja").write_text("{{ messages }}", encoding="utf-8")
    (pack_dir / "weights.bin").write_bytes(b"pack-weights")
    upstream_pack_json = write_json(
        ps_root / "data" / "strata-iq2_xs.json",
        {
            "exe": str(ps_root / "engine" / "strata"),
            "args": ["--pack", str(pack_dir)],
            "cwd": str(ps_root),
            "tokenizer": str(tok_dir),
            "model_name": "qwen3.8-flash-next-iq2_xs",
        },
    )
    details = create_candidate(req(upstream_pack_json, "pack"))
    loaded = load_config(details["candidate"]).config.to_dict()
    assert loaded["engine"]["family"] == "polystrata"
    assert loaded["model"]["kind"] == "directory"
    assert loaded["model"]["local_path"] == str(pack_dir.resolve())
    assert loaded["conditions"]["context_size"] == 4096
    assert "assets_path" not in loaded["model"]
    assert not (Path(details["candidate"]).parent / "model-assets.json").exists()

    cwd_gguf = write_gguf(
        ps_root / "shared.gguf", name="CwdModel", arch="qwen35moe", chat_template="{{ messages }}", payload=b"cwd-copy"
    )
    write_gguf(
        ps_root / "data" / "shared.gguf", name="DataModel", arch="qwen35moe", chat_template="{{ messages }}", payload=b"data-copy"
    )
    rel_json = write_json(
        ps_root / "data" / "strata-rel.json",
        {"exe": str(engine_bin), "args": ["--model", "shared.gguf", "--max-context", "16384"], "cwd": str(ps_root), "model_name": "qwen36-local"},
    )
    assert Path(create_candidate(req(rel_json, "rel"))["model"]) == cwd_gguf.resolve()

    details_override = create_candidate(req(upstream_pack_json, "pack-override", context_size=65536))
    override_cfg = json.loads(Path(details_override["polystrata_config"]).read_text(encoding="utf-8"))
    assert override_cfg["args"][override_cfg["args"].index("--max-context") + 1] == "65536"

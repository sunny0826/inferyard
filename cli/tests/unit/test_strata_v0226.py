from __future__ import annotations

import json
from pathlib import Path

import pytest

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.config.loader import load_config
from inferyard.config.local_engines.candidate import create
from inferyard.config.local_engines.polystrata import resolve_polystrata_model
from inferyard.config.local_engines.strata_qwen4 import validate_qwen4_assets
from inferyard.contracts.engine_timing import capture_timings, engine_rates
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.assets import assets
from inferyard.platforms.local_engines.detect import build_installation
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
    probe_polystrata_root,
    resolve_polystrata_server_script,
)
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    candidate_request,
    create_strata_layout,
    patch_platform,
    write_built_installation,
    write_executable,
    write_gguf,
    write_json,
)


def _req(inst: Path, model: Path, out: Path, results: Path, **kw):
    return candidate_request(
        installation=inst, model_path=model, out=out, output_root=results, **kw
    )


def test_versioned_strata_installation_is_detected_without_venv(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Darwin")
    root = tmp_path / "strata-v0.2.26"
    python, engine, terminal = create_strata_layout(root, with_vision=True)

    assert resolve_polystrata_server_script(root) == terminal / "serve" / "server.py"
    assert find_polystrata_engine_binaries(root, platform_system="Darwin") == {
        "strata": engine,
        "strata_q4": engine.parent / "strata-q4-lite",
    }
    found: list[dict] = []
    assert probe_polystrata_root(root, set(), found, preferred_python=python)
    assert found[0]["family"] == "strata"
    assert found[0]["working_directory"] == str(root)
    assert found[0]["data_dir"] == str(root / "Strata-data")
    assert found[0]["version"] == "v0.2.26"

    declaration = build_installation("strata", python)
    assert declaration["working_directory"] == str(root)
    assert (
        str(engine) in declaration["runtime_roots"]
        or str(engine.parent) in declaration["runtime_roots"]
    )


def test_qwen4_metal_config_create_preserves_loop_and_sidecars(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Darwin")
    root = tmp_path / "strata"
    python, _, terminal = create_strata_layout(root, with_vision=True)
    write_executable(terminal / "engine" / "strata", b"legacy-strata")
    installation = write_built_installation(tmp_path / "installation.json", "strata", python)

    model_dir = root / "Strata-data" / "models" / "qwen4-35b-a3b"
    experts = model_dir / "Qwen4-35B-A3B-Compact.strata"
    experts.parent.mkdir(parents=True, exist_ok=True)
    experts.write_bytes(b"strata-experts")
    ple = model_dir / "Qwen4-35B-A3B-PLE-Q4.gguf"
    ple.write_bytes(b"ple")
    metal = model_dir / "metal" / "compact"
    pack = metal / "pack"
    tokenizer = pack / "tokenizer"
    tokenizer.mkdir(parents=True)
    (tokenizer / "chat_template.jinja").write_text("{{ messages }}", encoding="utf-8")
    gguf = write_gguf(
        metal / "Compact.gguf",
        {
            "general.name": "Qwen4 Compact",
            "general.architecture": "qwen4exp",
            "qwen4exp.context_length": 262144,
            "qwen4exp.strata_experts": str(experts),
            "qwen4exp.strata_tier": "compact",
            "tokenizer.chat_template": "{{ messages }}",
        },
    )
    (metal / "profile.bin").write_bytes(b"profile")
    mtp = metal / "mtp" / "rt"
    mtp.mkdir(parents=True)
    mtp_gguf = mtp.parent / "mtp-q2_0.gguf"
    mtp_gguf.write_bytes(b"mtp-gguf")
    loop = model_dir / "Qwen4-35B-A3B-Loop.safetensors"
    loop.write_bytes(b"loop")
    config = write_json(
        root / "strata-qwen4-35b-a3b-compact.JSON",
        {
            "exe": "component:strata-q4-lite",
            "args": [
                "--pack", str(pack), "--native", str(gguf), "--native-dense-gguf", str(gguf),
                "--ple-gguf", str(ple), "--expert-profile", str(metal / "profile.bin"),
                "--spec", "2", "--max-context", "32768",
            ],
            "cwd": str(terminal),
            "tokenizer": str(tokenizer),
            "model_name": "qwen4-35b-a3b-compact",
            "arch": "qwen4exp_q4_lite",
            "backend": "metal",
            "effort": "high",
            "thinking": "on",
            "qwen4_mtp": str(mtp),
            "qwen4_mtp_mode": "auto",
            "qwen4_loop": str(loop),
            "loop_direct_t1": True,
        },
    )

    with pytest.raises(PreparationError, match="polystrata_served_model_alias_unsupported"):
        create(_req(installation, config, tmp_path / "alias-rejected", tmp_path / "results", served_model="benchmark-alias"))

    result = create(
        _req(installation, config, tmp_path / "candidate", tmp_path / "results", served_model="qwen4-35b-a3b-compact")
    )
    candidate = load_config(result["candidate"]).config.to_dict()
    derived = json.loads(Path(result["polystrata_config"]).read_text(encoding="utf-8"))
    assert candidate["engine"]["family"] == "strata"
    assert candidate["model"]["kind"] == "gguf"
    assert candidate["engine"]["served_model"] == "qwen4-35b-a3b-compact"
    assert candidate["engine"]["environment"]["STRATA_COMPONENTS_DIR"] == str(root / "components")
    assert "reasoning_mode" not in candidate["generation"]
    assert candidate["generation"]["max_tokens"] == 4096
    assert derived["model_name"] == "qwen4-35b-a3b-compact"
    assert derived["exe"] == "component:strata-q4-lite"
    assert "aliases" not in derived
    assert (derived["effort"], derived["qwen4_loop"], derived["qwen4_mtp"]) == ("high", str(loop), str(mtp))
    assert derived["args"][derived["args"].index("--max-context") + 1] == "16384"

    assets(candidate)
    for required_file, content in ((mtp_gguf, b"mtp-gguf"), (ple, b"ple")):
        required_file.unlink()
        with pytest.raises(PreflightError, match="polystrata_config_model_missing"):
            assets(candidate)
        required_file.write_bytes(content)


def test_qwen4_standalone_strata_config_uses_native_context_flag(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Linux")
    root = tmp_path / "strata"
    python, _, terminal = create_strata_layout(root, "0.1.74-linux-x64-cuda", with_vision=True)
    installation = write_built_installation(tmp_path / "installation.json", "strata", python)
    model_dir = root / "Strata-data" / "models" / "qwen4-35b-a3b"
    model_dir.mkdir(parents=True)
    experts = model_dir / "Qwen4-35B-A3B-Balanced.strata"
    experts.write_bytes(b"balanced")
    ple = model_dir / "Qwen4-35B-A3B-PLE-Q4.gguf"
    ple.write_bytes(b"ple")
    tokenizer = model_dir / "tokenizer"
    tokenizer.mkdir()
    (tokenizer / "chat_template.jinja").write_text("{{ messages }}", encoding="utf-8")
    write_json(
        root / "strata.json",
        {
            "exe": "component:strata-q4-lite/strata-q4-lite",
            "args": ["--model", str(experts), "--ple-gguf", str(ple), "--max-ctx", "32768"],
            "cwd": str(terminal),
            "tokenizer": str(tokenizer),
            "model_name": "qwen4-35b-a3b-balanced",
            "arch": "qwen4exp_q4_lite",
            "effort": "high",
        },
    )

    result = create(_req(installation, root, tmp_path / "candidate", tmp_path / "results", reasoning_mode="on"))
    candidate = load_config(result["candidate"]).config.to_dict()
    derived = json.loads(Path(result["polystrata_config"]).read_text(encoding="utf-8"))
    assert candidate["model"]["kind"] == "strata"
    assert candidate["model"]["packing"] == "Strata"
    assert derived["exe"] == "component:strata-q4-lite/strata-q4-lite"
    assert derived["args"][derived["args"].index("--max-ctx") + 1] == "16384"
    assert "--max-context" not in derived["args"]


def test_qwen4_reasoning_uses_native_effort_without_loop_overrides() -> None:
    for mode, effort in (("off", "none"), ("on", "high")):
        body = LocalEngineAdapter.request_body(
            {
                "engine": {"family": "strata", "served_model": "qwen4-35b-a3b-compact"},
                "generation": {"temperature": 0, "max_tokens": 4096, "reasoning_mode": mode},
            },
            "hello",
            stream=False,
        )
        assert body["reasoning_effort"] == effort
        assert "chat_template_kwargs" not in body
        assert not {"loop_passes", "loop_cd_omega", "loop_cd_thinking"} & body.keys()
    inherited = LocalEngineAdapter.request_body(
        {
            "engine": {"family": "polystrata", "served_model": "qwen4-35b-a3b-compact"},
            "generation": {"temperature": 0, "max_tokens": 4096},
        },
        "hello",
        stream=False,
    )
    assert "reasoning_effort" not in inherited
    assert "chat_template_kwargs" not in inherited


def test_strata_final_timings_include_accepted_output_with_mtp() -> None:
    definition = "strata.server.timings.v1"
    raw = {
        "cache_n": 0, "prompt_n": 80, "prompt_ms": 400.0,
        "predicted_n": 101, "predicted_ms": 500.0, "predicted_per_second": 17.5,
        "draft_n": 20, "draft_n_accepted": 8,
    }
    row = {
        "execution_state": "completed",
        "engine_build_verified": False,
        "engine_timings": [capture_timings(raw, final=True, definition=definition)],
    }
    rates = engine_rates(row)
    assert rates["L07"]["value"] == 17.5 and rates["L07"]["source"] == definition
    assert rates["L06"]["value"] == 200.0


def test_qwen4_direct_files_require_upstream_prepared_config(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    create_strata_layout(root)
    gguf = write_gguf(tmp_path / "trunk40.gguf", arch="qwen4exp", chat_template="{{ messages }}")
    strata = tmp_path / "Qwen4-35B-A3B-Compact.strata"
    strata.write_bytes(b"experts")
    for model in (gguf, strata):
        with pytest.raises(PreparationError, match="polystrata_config_required"):
            resolve_polystrata_model(
                {"working_directory": str(root)}, model, tmp_path / "out", 32768,
                system="Darwin", served_model=None, port=48857,
            )


def test_qwen4_asset_validation_rejects_missing_or_mismatched_experts(tmp_path: Path) -> None:
    pack = tmp_path / "pack"
    pack.mkdir()
    ple = tmp_path / "ple.gguf"
    ple.write_bytes(b"ple")
    experts = tmp_path / "Qwen4-35B-A3B-Compact.strata"
    experts.write_bytes(b"experts")

    def resolve(raw: str, _: tuple[Path, ...]) -> Path | None:
        path = Path(raw)
        return path.resolve(strict=True) if path.exists() else None

    def make_payload(gguf: Path, *, with_ple: bool = True) -> dict:
        args = ["--pack", str(pack), "--native", str(gguf), "--native-dense-gguf", str(gguf)]
        if with_ple:
            args.extend(["--ple-gguf", str(ple)])
        return {"model_name": "qwen4-35b-a3b-compact", "arch": "qwen4exp_q4_lite", "args": args}

    cases = [
        ("Compact.gguf", str(tmp_path / "missing.strata"), "compact", True, "polystrata_model_unsupported"),
        ("Compact-linked.gguf", str(experts), "balanced", True, "polystrata_model_unsupported"),
        ("Compact-valid.gguf", str(experts), "compact", False, "polystrata_config_model_missing"),
    ]
    for fname, exp_path, tier, with_ple, err in cases:
        gguf = write_gguf(
            tmp_path / fname,
            {"general.architecture": "qwen4exp", "qwen4exp.strata_experts": exp_path, "qwen4exp.strata_tier": tier},
        )
        with pytest.raises(PreparationError, match=err):
            validate_qwen4_assets(make_payload(gguf, with_ple=with_ple), gguf, (tmp_path,), resolve)


def test_versioned_layout_rejects_symlinked_engine(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    _, engine, _ = create_strata_layout(root)
    actual = tmp_path / "outside-strata"
    engine.rename(actual)
    engine.symlink_to(actual)
    assert find_polystrata_engine_binaries(root, platform_system="Darwin") == {
        "strata_q4": engine.parent / "strata-q4-lite"
    }


def test_component_selection_uses_platform(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    _, mac_engine, _ = create_strata_layout(root)
    windows = root / "components" / "shapes" / "q4_lite" / "engine" / "0.1.74-windows-x64-cuda"
    win_engine = write_executable(windows / "strata.exe", b"test")
    win_q4 = write_executable(windows / "strata-q4-lite.exe", b"test")
    assert find_polystrata_engine_binaries(root, platform_system="Darwin")["strata"] == mac_engine
    assert find_polystrata_engine_binaries(root, platform_system="Windows") == {
        "strata": win_engine,
        "strata_q4": win_q4,
    }


def test_strata_decode_rate_stays_missing_when_native_rate_is_null() -> None:
    raw = {
        "cache_n": 0, "prompt_n": 80, "prompt_ms": 400.0,
        "predicted_n": 101, "predicted_ms": 500.0, "predicted_per_second": None,
    }
    row = {
        "execution_state": "completed",
        "engine_build_verified": False,
        "engine_timings": [capture_timings(raw, final=True, definition="strata.server.timings.v1")],
    }
    result = engine_rates(row)["L07"]
    assert result["value"] is None and result["reason"] == "engine_decode_rate_missing"

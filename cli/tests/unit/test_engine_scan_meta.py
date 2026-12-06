"""Unit tests for engine metadata extraction in asset_scan, model_roots, and NodeRPC."""

from __future__ import annotations

import asyncio
import os
from pathlib import Path

from inferyard.contracts import node_protocol as protocol
from inferyard.node.model_roots import merge_managed_engine_installations
from inferyard.node.rpc import NodeRPC
from inferyard.platforms.asset_scan import scan_assets
from tests.factories import write_dist_metadata, write_executable, write_json


def _seed_llama_prepare(engine_dir: Path, payload: dict) -> Path:
    binary = write_executable(engine_dir / "llama-server")
    write_json(engine_dir / "engine-prepare.json", payload)
    return binary


def test_protocol_constants_present():
    assert protocol.METHOD_JOB_SPEED_RESULT == "job.speed_result"
    assert protocol.JOB_ACTION_CANDIDATE_RUN == "candidate_run"
    assert protocol.JOB_ACTION_CONTEXT_SPEED == "context_speed"


def test_scan_assets_omits_extended_meta_by_default_and_checks_deletable(tmp_path: Path):
    _seed_llama_prepare(tmp_path / "engines" / "llama-cpp-b8508", {"family": "llama-cpp", "engine_release": "b8508"})
    result = scan_assets([], [tmp_path / "engines"])
    assert len(result["engines"]) == 1 and set(result["engines"][0].keys()) == {"path", "receipt", "modified_ns"}

    workspace_engines = tmp_path / "workspace" / "engines"
    workspace_engines.mkdir(parents=True)
    _seed_llama_prepare(tmp_path / "external" / "llama-cpp-b8508", {"family": "llama-cpp", "engine_release": "b8508"})
    ext = scan_assets([], [tmp_path / "external"], include_engine_meta=True, deletable_roots=[workspace_engines])
    assert len(ext["engines"]) == 1 and ext["engines"][0]["managed"] is True and ext["engines"][0]["deletable"] is False


def test_scan_assets_extracts_binary_engine_metadata_and_prism_release_tag(tmp_path: Path):
    engines_root = tmp_path / "engines"
    for mode, profile in (("cpu", "windows-x64-cpu"), ("cuda", "windows-x64-cuda")):
        engine_dir = engines_root / f"prism-{mode}"
        write_executable(engine_dir / "llama-server")
        write_json(
            engine_dir / "runtime-receipt.json",
            {
                "kind": "community_runtime_receipt.v1", "profile": profile, "mode": mode,
                "engine_release": "prism-b10743-adfffbe",
                "archives": [{"role": "engine", "source_url": f"https://example.invalid/llama-{mode}.zip"}],
            },
        )
    result = scan_assets([], [engines_root], include_engine_meta=True, deletable_roots=[engines_root])
    by_dist = {item["distribution"]: item for item in result["engines"]}
    assert set(by_dist.keys()) == {"prism-b10743-adfffbe-cpu", "prism-b10743-adfffbe-cuda"}
    for item in by_dist.values():
        assert (item["version"], item["family"], item["install_mode"], item["managed"], item["deletable"]) == (
            "prism-b10743-adfffbe", "llama-cpp", "binary", True, True,
        )

    prism_root = tmp_path / "prism_root"
    _seed_llama_prepare(
        prism_root / "llama-cpp-prism",
        {"kind": "engine_prepare.v1", "source_url": "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-b12232-bin-macos-arm64.tar.gz"},
    )
    prism = scan_assets([], [prism_root], include_engine_meta=True, deletable_roots=[prism_root])
    assert len(prism["engines"]) == 1
    assert (prism["engines"][0]["version"], prism["engines"][0]["distribution"]) == ("prism-b12232-f702476", "prism-b12232-f702476-metal")


def test_merge_managed_engine_installations_handles_missing_metadata_version_and_coexisting_binary(tmp_path: Path):
    engines_root = tmp_path / "engines"

    venv_dir = engines_root / "mlx-lm-latest"
    venv_py = write_executable(venv_dir / "venv" / "bin" / "python3")
    write_dist_metadata(venv_dir / "venv", "mlx_lm", "mlx-lm", version=None, py_ver="python3.15", dist_version="0.24.1")
    write_json(venv_dir / "installation.json", {"family": "mlx-lm", "version": "0.24.0", "executable": str(venv_py)})

    bin_dir = engines_root / "llama-b8508-cuda"
    llama_bin = write_executable(bin_dir / "llama-server")
    write_json(bin_dir / "installation.json", {"family": "llama-cpp", "version": "b9001", "executable": str(llama_bin)})

    mixed_dir = engines_root / "mixed-dir"
    mixed_llama = write_executable(mixed_dir / "llama-server")
    mixed_py = write_executable(mixed_dir / "venv" / "bin" / "python3")
    write_json(mixed_dir / "installation.json", {"family": "vllm", "version": "0.8.2", "executable": str(mixed_py)})

    scan = scan_assets([], [engines_root], include_engine_meta=True, deletable_roots=[engines_root])
    merged = merge_managed_engine_installations(scan, [engines_root], include_engine_meta=True, deletable_roots=[engines_root])
    by_path = {item["path"]: item for item in merged["engines"]}
    assert by_path[str((venv_dir / "installation.json").resolve())]["version"] == "0.24.0"
    assert (by_path[str(llama_bin.resolve())]["version"], by_path[str(llama_bin.resolve())]["distribution"], by_path[str(llama_bin.resolve())]["managed"]) == ("b9001", "b9001-cuda", True)
    assert by_path[str(mixed_llama.resolve())]["managed"] is False
    assert (by_path[str((mixed_dir / "installation.json").resolve())]["family"], by_path[str((mixed_dir / "installation.json").resolve())]["version"]) == ("vllm", "0.8.2")


def test_rpc_assets_scan_respects_include_engine_meta_flag(tmp_path: Path):
    state_dir = tmp_path / "node"
    _seed_llama_prepare(state_dir / "workspace" / "engines" / "llama-cpp-b8508", {"family": "llama-cpp", "engine_release": "b8508"})
    rpc = NodeRPC(state_dir, supervisor=None, jobs=None)
    legacy = asyncio.run(rpc.call(protocol.METHOD_NODE_ASSETS_SCAN, {}))
    assert set(legacy["engines"][0].keys()) == {"path", "receipt", "modified_ns"}
    enriched = asyncio.run(rpc.call(protocol.METHOD_NODE_ASSETS_SCAN, {"include_engine_meta": True}))
    assert (enriched["engines"][0]["version"], enriched["engines"][0]["deletable"]) == ("b8508", True)


def test_merge_does_not_override_receipt_version_from_empty_venv_dir_or_mark_external_deletable(tmp_path: Path):
    workspace_engines, external_engines = tmp_path / "workspace" / "engines", tmp_path / "external"
    inst_dir = workspace_engines / "llama-b8508"
    llama_bin = _seed_llama_prepare(inst_dir, {"family": "llama-cpp", "engine_release": "b9001"})
    (inst_dir / "venv").mkdir()
    write_json(inst_dir / "installation.json", {"family": "llama-cpp", "executable": str(llama_bin)})

    ext_bin = write_executable(external_engines / "ext-llama" / "llama-server")
    if os.name != "nt":
        link_dir = workspace_engines / "linked-ext"
        link_dir.mkdir(parents=True)
        link_exe = link_dir / "llama-server"
        link_exe.symlink_to(ext_bin)
        write_json(link_dir / "installation.json", {"family": "llama-cpp", "version": "b7777", "executable": str(link_exe)})

    roots = [workspace_engines, external_engines]
    scan = scan_assets([], roots, include_engine_meta=True, deletable_roots=[workspace_engines])
    merged = merge_managed_engine_installations(scan, roots, include_engine_meta=True, deletable_roots=[workspace_engines])
    by_path = {item["path"]: item for item in merged["engines"]}
    assert by_path[str(llama_bin.resolve())]["version"] == "b9001"
    if os.name != "nt":
        assert by_path[str(ext_bin.resolve())]["deletable"] is False

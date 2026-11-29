"""Unit tests for engine metadata extraction in asset_scan, model_roots, and NodeRPC."""

from __future__ import annotations

import asyncio
import json
import os
from pathlib import Path

from inferyard.contracts import node_protocol as protocol
from inferyard.node.model_roots import merge_managed_engine_installations
from inferyard.node.rpc import NodeRPC
from inferyard.platforms.asset_scan import scan_assets


def _make_executable(path: Path) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    if os.name != "nt":
        path.chmod(0o755)


def test_protocol_constants_present():
    assert protocol.METHOD_JOB_SPEED_RESULT == "job.speed_result"
    assert protocol.JOB_ACTION_CANDIDATE_RUN == "candidate_run"
    assert protocol.JOB_ACTION_CONTEXT_SPEED == "context_speed"


def test_scan_assets_omits_extended_meta_by_default_for_old_clients(tmp_path: Path):
    engine_dir = tmp_path / "engines" / "llama-cpp-b8508"
    binary = engine_dir / "llama-server"
    _make_executable(binary)
    (engine_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8508"}), encoding="utf-8"
    )

    result = scan_assets([], [tmp_path / "engines"])
    assert len(result["engines"]) == 1
    assert set(result["engines"][0].keys()) == {"path", "receipt", "modified_ns"}


def test_scan_assets_extracts_binary_engine_metadata_and_distinguishes_cpu_cuda(tmp_path: Path):
    engines_root = tmp_path / "engines"
    for mode, profile in (("cpu", "windows-x64-cpu"), ("cuda", "windows-x64-cuda")):
        engine_dir = engines_root / f"prism-{mode}"
        binary = engine_dir / "llama-server"
        _make_executable(binary)
        (engine_dir / "runtime-receipt.json").write_text(
            json.dumps(
                {
                    "kind": "community_runtime_receipt.v1",
                    "profile": profile,
                    "mode": mode,
                    "engine_release": "prism-b10743-adfffbe",
                    "archives": [
                        {"role": "engine", "source_url": f"https://example.invalid/llama-{mode}.zip"}
                    ],
                }
            ),
            encoding="utf-8",
        )

    result = scan_assets(
        [], [engines_root], include_engine_meta=True, deletable_roots=[engines_root]
    )
    by_dist = {item["distribution"]: item for item in result["engines"]}
    assert set(by_dist.keys()) == {"prism-b10743-adfffbe-cpu", "prism-b10743-adfffbe-cuda"}
    for item in by_dist.values():
        assert item["version"] == "prism-b10743-adfffbe"
        assert item["family"] == "llama-cpp"
        assert item["install_mode"] == "binary"
        assert item["managed"] is True
        assert item["deletable"] is True


def test_scan_assets_outside_workspace_not_deletable(tmp_path: Path):
    workspace_engines = tmp_path / "workspace" / "engines"
    workspace_engines.mkdir(parents=True)
    external_dir = tmp_path / "external" / "llama-cpp-b8508"
    binary = external_dir / "llama-server"
    _make_executable(binary)
    (external_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8508"}), encoding="utf-8"
    )

    result = scan_assets(
        [], [tmp_path / "external"], include_engine_meta=True, deletable_roots=[workspace_engines]
    )
    assert len(result["engines"]) == 1
    assert result["engines"][0]["managed"] is True
    assert result["engines"][0]["deletable"] is False


def test_merge_managed_engine_installations_handles_missing_metadata_version_and_coexisting_binary(
    tmp_path: Path,
):
    engines_root = tmp_path / "engines"

    # Case 1: venv METADATA missing Version header falls back to installation.json version.
    venv_dir = engines_root / "mlx-lm-latest"
    venv_py = venv_dir / "venv" / "bin" / "python3"
    _make_executable(venv_py)
    dist_info = venv_dir / "venv" / "lib" / "python3.15" / "site-packages" / "mlx_lm-0.24.1.dist-info"
    dist_info.mkdir(parents=True, exist_ok=True)
    (dist_info / "METADATA").write_text("Metadata-Version: 2.1\nName: mlx-lm\n", encoding="utf-8")
    (venv_dir / "installation.json").write_text(
        json.dumps({"family": "mlx-lm", "version": "0.24.0", "executable": str(venv_py)}),
        encoding="utf-8",
    )

    # Case 2: installation.json alongside llama-server in directory named llama-b8508-cuda
    # overrides weak directory-inferred version and recomputes distribution.
    bin_dir = engines_root / "llama-b8508-cuda"
    llama_bin = bin_dir / "llama-server"
    _make_executable(llama_bin)
    (bin_dir / "installation.json").write_text(
        json.dumps({"family": "llama-cpp", "version": "b9001", "executable": str(llama_bin)}),
        encoding="utf-8",
    )

    # Case 3: installation.json pointing to a different executable in same dir is kept separate.
    mixed_dir = engines_root / "mixed-dir"
    mixed_llama = mixed_dir / "llama-server"
    mixed_py = mixed_dir / "venv" / "bin" / "python3"
    _make_executable(mixed_llama)
    _make_executable(mixed_py)
    (mixed_dir / "installation.json").write_text(
        json.dumps({"family": "vllm", "version": "0.8.2", "executable": str(mixed_py)}),
        encoding="utf-8",
    )

    scan = scan_assets(
        [], [engines_root], include_engine_meta=True, deletable_roots=[engines_root]
    )
    merged = merge_managed_engine_installations(
        scan, [engines_root], include_engine_meta=True, deletable_roots=[engines_root]
    )
    by_path = {item["path"]: item for item in merged["engines"]}
    assert by_path[str((venv_dir / "installation.json").resolve())]["version"] == "0.24.0"
    assert by_path[str(llama_bin.resolve())]["version"] == "b9001"
    assert by_path[str(llama_bin.resolve())]["distribution"] == "b9001-cuda"
    assert by_path[str(llama_bin.resolve())]["managed"] is True
    assert by_path[str(mixed_llama.resolve())]["managed"] is False
    assert by_path[str((mixed_dir / "installation.json").resolve())]["family"] == "vllm"
    assert by_path[str((mixed_dir / "installation.json").resolve())]["version"] == "0.8.2"


def test_scan_assets_extracts_prism_release_tag_from_source_url(tmp_path: Path):
    engines_root = tmp_path / "engines"
    prism_dir = engines_root / "llama-cpp-prism"
    _make_executable(prism_dir / "llama-server")
    (prism_dir / "engine-prepare.json").write_text(
        json.dumps(
            {
                "kind": "engine_prepare.v1",
                "source_url": "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-b12232-bin-macos-arm64.tar.gz",
            }
        ),
        encoding="utf-8",
    )

    result = scan_assets(
        [], [engines_root], include_engine_meta=True, deletable_roots=[engines_root]
    )
    assert len(result["engines"]) == 1
    assert result["engines"][0]["version"] == "prism-b12232-f702476"
    assert result["engines"][0]["distribution"] == "prism-b12232-f702476-metal"


def test_rpc_assets_scan_respects_include_engine_meta_flag(tmp_path: Path):
    state_dir = tmp_path / "node"
    engine_dir = state_dir / "workspace" / "engines" / "llama-cpp-b8508"
    _make_executable(engine_dir / "llama-server")
    (engine_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8508"}), encoding="utf-8"
    )
    rpc = NodeRPC(state_dir, supervisor=None, jobs=None)

    legacy = asyncio.run(rpc.call(protocol.METHOD_NODE_ASSETS_SCAN, {}))
    assert set(legacy["engines"][0].keys()) == {"path", "receipt", "modified_ns"}

    enriched = asyncio.run(
        rpc.call(protocol.METHOD_NODE_ASSETS_SCAN, {"include_engine_meta": True})
    )
    assert enriched["engines"][0]["version"] == "b8508"
    assert enriched["engines"][0]["deletable"] is True


def test_merge_does_not_override_receipt_version_from_empty_venv_dir_or_mark_external_deletable(
    tmp_path: Path,
):
    workspace_engines = tmp_path / "workspace" / "engines"
    external_engines = tmp_path / "external"

    # Case 1: receipt gives b9001, directory is llama-b8508 with an empty venv/ and no version in installation.json.
    inst_dir = workspace_engines / "llama-b8508"
    llama_bin = inst_dir / "llama-server"
    _make_executable(llama_bin)
    (inst_dir / "venv").mkdir()
    (inst_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b9001"}), encoding="utf-8"
    )
    (inst_dir / "installation.json").write_text(
        json.dumps({"family": "llama-cpp", "executable": str(llama_bin)}), encoding="utf-8"
    )

    # Case 2: workspace installation.json symlinks to an external binary -> must stay deletable=False.
    ext_bin = external_engines / "ext-llama" / "llama-server"
    _make_executable(ext_bin)
    link_dir = workspace_engines / "linked-ext"
    link_dir.mkdir(parents=True)
    link_exe = link_dir / "llama-server"
    if os.name != "nt":
        link_exe.symlink_to(ext_bin)
        (link_dir / "installation.json").write_text(
            json.dumps({"family": "llama-cpp", "version": "b7777", "executable": str(link_exe)}),
            encoding="utf-8",
        )

    scan = scan_assets(
        [],
        [workspace_engines, external_engines],
        include_engine_meta=True,
        deletable_roots=[workspace_engines],
    )
    merged = merge_managed_engine_installations(
        scan,
        [workspace_engines, external_engines],
        include_engine_meta=True,
        deletable_roots=[workspace_engines],
    )
    by_path = {item["path"]: item for item in merged["engines"]}
    assert by_path[str(llama_bin.resolve())]["version"] == "b9001"
    if os.name != "nt":
        assert by_path[str(ext_bin.resolve())]["deletable"] is False

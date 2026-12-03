"""Contract tests for unified managed-engine receipts, `engine prepare-venv`, and `assets scan`."""

from __future__ import annotations

import gzip
import io
import json
import os
import subprocess
import tarfile
import zipfile
from contextlib import contextmanager
from pathlib import Path

import httpx
import pytest

from inferyard.application import asset_scan as asset_scan_app
from inferyard.application import engine_prepare_venv as prepare_venv_app
from inferyard.application.types import CommandRequest
from inferyard.cli import main as cli_main
from inferyard.node.engine_venv import install_managed_venv
from inferyard.provisioning import engine_prepare
from inferyard.provisioning.managed_engine_receipt import (
    MANAGED_ENGINE_DEFINITION,
    MANAGED_ENGINE_RECEIPT_NAME,
    read_managed_engine_receipt,
)
from inferyard.provisioning.preparation_io import PreparationError


def _make_exec(path: Path) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
    if os.name != "nt":
        path.chmod(0o755)


def _venv_py(dest: Path) -> Path:
    return dest / "venv" / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")


def _tar_gz(entries: list[tuple[str, bytes, int]]) -> bytes:
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as pkg:
            for name, data, mode in entries:
                info = tarfile.TarInfo(name)
                info.size = len(data)
                info.mode = mode
                pkg.addfile(info, io.BytesIO(data))
    return buf.getvalue()


def _zip_bytes(entries: dict[str, bytes]) -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as pkg:
        for name, data in entries.items():
            pkg.writestr(zipfile.ZipInfo(name), data)
    return buf.getvalue()


class _FakeResponse:
    def __init__(self, body: bytes):
        self._body = body
        self.status_code = 200
        self.headers = httpx.Headers({"content-length": str(len(body))})

    def iter_raw(self):
        yield self._body


class _FakeClient:
    def __init__(self, routes: dict[str, bytes]):
        self._routes = routes

    @contextmanager
    def stream(self, _method, url, **_kwargs):
        yield _FakeResponse(self._routes[url])


def _fake_init_installation(request: CommandRequest):
    out = Path(request.out)
    out.parent.mkdir(parents=True, exist_ok=True)
    payload = {
        "schema_version": 3,
        "definition": "local-engine-installation.v1",
        "family": request.family,
        "executable": str(request.executable),
        "working_directory": str(request.working_directory),
        "runtime_roots": [str(r) for r in (request.runtime_roots or ())],
        "environment": {},
    }
    out.write_text(json.dumps(payload, indent=2) + "\n", encoding="utf-8")
    return 0, CommandRequest("engine init-installation")


def test_prepare_venv_fresh_and_upgrade_writes_unified_receipt(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "vllm-0.31.0"
    calls: list[list[str]] = []

    def fake_run(cmd, **_kwargs):
        calls.append(list(cmd))
        if cmd[1] == "venv":
            _make_exec(_venv_py(dest))
        elif cmd[1:3] == ["pip", "install"]:
            ver = "0.32.0" if "--upgrade" in cmd else "0.31.0+cpu"
            site = dest / "venv" / "lib" / "python3.12" / "site-packages"
            for old in site.glob("vllm-*.dist-info"):
                for f in old.iterdir():
                    f.unlink()
                old.rmdir()
            dist = site / f"vllm-{ver}.dist-info"
            dist.mkdir(parents=True, exist_ok=True)
            (dist / "METADATA").write_text(
                f"Metadata-Version: 2.1\nName: vllm\nVersion: {ver}\n", encoding="utf-8"
            )
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.node.engine_ops.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", fake_run)
    monkeypatch.setattr("inferyard.application.engine_detect.execute", _fake_init_installation)

    raw_wheel = "https://user:secret@example.invalid/wheels/vllm_metal-0.31.0-cp312-macosx_arm64.whl?token=topsecret#frag"
    code, res = prepare_venv_app.execute(
        CommandRequest(
            "engine prepare-venv",
            family="vllm",
            out=dest,
            venv_packages=["vllm==0.31.0"],
            venv_wheel_urls=[raw_wheel],
            venv_python="3.12",
            engine_release_id="vllm-0.31.0",
            engine_build_id="engine-vllm-macos-arm64",
        )
    )
    assert code == 0
    assert res.status == "prepared"
    assert res.details["version"] == "0.31.0+cpu"
    assert any(raw_wheel in cmd for cmd in calls)

    receipt = read_managed_engine_receipt(dest)
    assert receipt is not None
    assert receipt["definition"] == MANAGED_ENGINE_DEFINITION
    assert receipt["family"] == "vllm"
    assert receipt["install_mode"] == "managed_venv"
    assert receipt["version"] == "0.31.0+cpu"
    assert receipt["release_id"] == "vllm-0.31.0"
    assert receipt["build_id"] == "engine-vllm-macos-arm64"
    assert receipt["source_url"] == "https://example.invalid/wheels/vllm_metal-0.31.0-cp312-macosx_arm64.whl"
    assert "secret" not in (dest / MANAGED_ENGINE_RECEIPT_NAME).read_text(encoding="utf-8")
    assert "topsecret" not in (dest / MANAGED_ENGINE_RECEIPT_NAME).read_text(encoding="utf-8")
    assert receipt["installed_at"].endswith("Z")
    inst_doc = json.loads((dest / "installation.json").read_text(encoding="utf-8"))
    assert inst_doc["version"] == "0.31.0+cpu"
    original_installed_at = receipt["installed_at"]

    # Upgrade in place updates version and preserves release/build/source metadata.
    code_up, res_up = prepare_venv_app.execute(
        CommandRequest(
            "engine prepare-venv",
            family="vllm",
            out=dest,
            venv_packages=["vllm"],
            upgrade_venv=True,
        )
    )
    assert code_up == 0
    assert res_up.details["version"] == "0.32.0"
    receipt_up = read_managed_engine_receipt(dest)
    assert receipt_up is not None
    assert receipt_up["version"] == "0.32.0"
    assert receipt_up["release_id"] == "vllm-0.31.0"
    assert receipt_up["build_id"] == "engine-vllm-macos-arm64"
    assert receipt_up["installed_at"] == original_installed_at
    assert json.loads((dest / "installation.json").read_text(encoding="utf-8"))["version"] == "0.32.0"
    assert any(cmd[1] == "venv" for cmd in calls)
    assert any("--upgrade" in cmd for cmd in calls)


def test_prepare_venv_validation_and_partial_cleanup(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "mlx-fail"

    # Missing packages and wheel_urls is blocked without creating target.
    code, res = prepare_venv_app.execute(
        CommandRequest("engine prepare-venv", family="mlx-lm", out=dest)
    )
    assert code == 2
    assert res.limitations == ("invalid_input",)
    assert not dest.exists()

    # Leading-dash package spec is rejected.
    code_flag, res_flag = prepare_venv_app.execute(
        CommandRequest(
            "engine prepare-venv",
            family="mlx-lm",
            out=dest,
            venv_packages=["--extra-index-url=http://evil"],
        )
    )
    assert code_flag == 2
    assert res_flag.limitations == ("invalid_input",)

    # Partial venv dir is cleaned up on pip install failure.
    def failing_run(cmd, **_kwargs):
        if cmd[1] == "venv":
            _make_exec(_venv_py(dest))
            return subprocess.CompletedProcess(cmd, 0, "", "")
        raise subprocess.CalledProcessError(1, cmd, stderr="No matching distribution")

    monkeypatch.setattr("inferyard.node.engine_ops.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", failing_run)
    code_err, res_err = prepare_venv_app.execute(
        CommandRequest(
            "engine prepare-venv",
            family="mlx-lm",
            out=dest,
            venv_packages=["mlx-lm==99.0.0"],
        )
    )
    assert code_err == 2
    assert res_err.limitations == ("engine_install_failed",)
    assert not dest.exists()

    # Dependency-only wheel (e.g. mlx without mlx-lm) must fail before registration and clean up.
    dep_only = tmp_path / "engines" / "mlx-dep-only"

    def dep_only_run(cmd, **_kwargs):
        if cmd[1] == "venv":
            _make_exec(_venv_py(dep_only))
        elif cmd[1:3] == ["pip", "install"]:
            dist = dep_only / "venv" / "lib" / "python3.12" / "site-packages" / "mlx-0.25.0.dist-info"
            dist.mkdir(parents=True, exist_ok=True)
            (dist / "METADATA").write_text(
                "Metadata-Version: 2.1\nName: mlx\nVersion: 0.25.0\n", encoding="utf-8"
            )
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", dep_only_run)
    code_dep, res_dep = prepare_venv_app.execute(
        CommandRequest(
            "engine prepare-venv",
            family="mlx-lm",
            out=dep_only,
            venv_wheel_urls=["https://example.invalid/mlx-0.25.0-cp312-macosx_arm64.whl"],
        )
    )
    assert code_dep == 2
    assert res_dep.limitations == ("engine_install_failed",)
    assert res_dep.details == {"failure_cause": "engine_package_missing:mlx-lm"}
    assert not dep_only.exists()

    # Upgrade must reject a symlinked install directory without invoking uv.
    if os.name != "nt":
        real_dir = tmp_path / "engines" / "real-mlx"
        real_py = _venv_py(real_dir)
        _make_exec(real_py)
        (real_dir / "installation.json").write_text(
            json.dumps({"family": "mlx-lm", "executable": str(real_py)}), encoding="utf-8"
        )
        link_dir = tmp_path / "engines" / "current-mlx"
        link_dir.symlink_to(real_dir)
        called = False

        def unexpected_run(cmd, **_kwargs):
            nonlocal called
            called = True
            return subprocess.CompletedProcess(cmd, 0, "", "")

        monkeypatch.setattr("inferyard.provisioning.managed_venv.subprocess.run", unexpected_run)
        code_sym, res_sym = prepare_venv_app.execute(
            CommandRequest(
                "engine prepare-venv",
                family="mlx-lm",
                out=link_dir,
                venv_packages=["mlx-lm"],
                upgrade_venv=True,
            )
        )
        assert code_sym == 2
        assert res_sym.limitations == ("invalid_input",)
        assert called is False


def test_node_install_managed_venv_self_heals_missing_receipt_on_upgrade(tmp_path: Path, monkeypatch):
    dest = tmp_path / "engines" / "mlx-lm-0.32.2"
    venv_py = _venv_py(dest)
    _make_exec(venv_py)
    (dest / "installation.json").write_text(
        json.dumps(
            {
                "schema_version": 3,
                "definition": "local-engine-installation.v1",
                "family": "mlx-lm",
                "executable": str(venv_py),
                "working_directory": str(dest),
                "runtime_roots": [str(dest / "venv")],
                "environment": {},
                "version": "0.31.0",
            }
        ),
        encoding="utf-8",
    )

    def fake_run(cmd, **_kwargs):
        dist = dest / "venv" / "lib" / "python3.12" / "site-packages" / "mlx_lm-0.32.2.dist-info"
        dist.mkdir(parents=True, exist_ok=True)
        (dist / "METADATA").write_text(
            "Metadata-Version: 2.1\nName: mlx-lm\nVersion: 0.32.2\n", encoding="utf-8"
        )
        return subprocess.CompletedProcess(cmd, 0, "", "")

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "/usr/bin/uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)
    result = install_managed_venv(
        dest,
        {"family": "mlx-lm", "packages": ["mlx-lm"], "install_mode": "managed_venv"},
        progress_stream=False,
        upgrade=True,
    )
    assert result["version"] == "0.32.2"
    receipt = read_managed_engine_receipt(dest)
    assert receipt is not None
    assert receipt["family"] == "mlx-lm"
    assert receipt["install_mode"] == "managed_venv"
    assert receipt["version"] == "0.32.2"


def test_engine_prepare_writes_managed_receipt_for_llama_and_ninfer_and_blocks_smuggled_receipt(
    tmp_path: Path,
):
    (tmp_path / "engines").mkdir(parents=True)
    llama_url = "https://github.com/PrismML-Eng/llama.cpp/releases/download/prism-b12232-f702476/llama-prism-b12232-bin-macos-arm64.tar.gz"
    llama_payload = _tar_gz([("llama-prism/llama-server", b"#!/bin/sh\nexit 0\n", 0o755)])
    llama_out = tmp_path / "engines" / "llama-prism"
    engine_prepare.prepare(llama_url, llama_out, client=_FakeClient({llama_url: llama_payload}))
    llama_receipt = read_managed_engine_receipt(llama_out)
    assert llama_receipt is not None
    assert llama_receipt["family"] == "llama-cpp"
    assert llama_receipt["install_mode"] == "binary"
    assert llama_receipt["version"] == "prism-b12232-f702476"
    assert llama_receipt["source_url"] == llama_url

    ninfer_url = "https://github.com/kvmem/kvmem/releases/download/v0.4.2/ninfer-linux-x64.tar.gz"
    ninfer_payload = _tar_gz([("ninfer-serve", b"#!/bin/sh\nexit 0\n", 0o755)])
    ninfer_out = tmp_path / "engines" / "ninfer-0.4.2"
    engine_prepare.prepare(ninfer_url, ninfer_out, client=_FakeClient({ninfer_url: ninfer_payload}))
    ninfer_receipt = read_managed_engine_receipt(ninfer_out)
    assert ninfer_receipt is not None
    assert ninfer_receipt["family"] == "ninfer"
    assert ninfer_receipt["install_mode"] == "binary"
    assert ninfer_receipt["version"] == "v0.4.2"
    assert (ninfer_out / "installation.json").is_file()

    # Smuggled receipts (top-level or nested inside a wrapper directory) must be rejected.
    for archive_name, member_path in (
        ("smuggle.tar.gz", MANAGED_ENGINE_RECEIPT_NAME),
        ("nested-receipt.tar.gz", f"llama-wrap/{MANAGED_ENGINE_RECEIPT_NAME}"),
        ("nested-prepare.tar.gz", "llama-wrap/engine-prepare.json"),
    ):
        bad_tar_url = f"https://example.test/{archive_name}"
        bad_tar = _tar_gz(
            [
                ("llama-wrap/llama-server", b"bin", 0o755),
                (member_path, b'{"definition":"inferyard-managed-engine.v1"}', 0o644),
            ]
        )
        with pytest.raises(PreparationError, match="unsafe_archive_entry"):
            engine_prepare.prepare(
                bad_tar_url,
                tmp_path / f"bad-{archive_name}",
                client=_FakeClient({bad_tar_url: bad_tar}),
            )

    for archive_name, member_path in (
        ("smuggle.zip", MANAGED_ENGINE_RECEIPT_NAME),
        ("nested-receipt.zip", f"llama-wrap/{MANAGED_ENGINE_RECEIPT_NAME}"),
        ("nested-prepare.zip", "llama-wrap/engine-prepare.json"),
    ):
        bad_zip_url = f"https://example.test/{archive_name}"
        bad_zip = _zip_bytes(
            {
                "llama-wrap/llama-server": b"bin",
                member_path: b'{"definition":"inferyard-managed-engine.v1"}',
            }
        )
        with pytest.raises(PreparationError, match="unsafe_archive_entry"):
            engine_prepare.prepare(
                bad_zip_url,
                tmp_path / f"bad-{archive_name}",
                client=_FakeClient({bad_zip_url: bad_zip}),
            )


def test_cli_assets_scan_discovers_managed_installations_and_respects_meta_flag(
    tmp_path: Path, capsys
):
    engines = tmp_path / "engines"
    # 1. Binary llama-cpp with managed receipt only.
    llama_dir = engines / "llama-cpp-b12887"
    llama_bin = llama_dir / "llama-server"
    _make_exec(llama_bin)
    (llama_dir / MANAGED_ENGINE_RECEIPT_NAME).write_text(
        json.dumps(
            {
                "definition": MANAGED_ENGINE_DEFINITION,
                "family": "llama-cpp",
                "version": "b12887",
                "install_mode": "binary",
            }
        ),
        encoding="utf-8",
    )
    # 2. Managed venv engine (vllm).
    vllm_dir = engines / "vllm-0.31.0"
    vllm_py = _venv_py(vllm_dir)
    _make_exec(vllm_py)
    dist = vllm_dir / "venv" / "lib" / "python3.12" / "site-packages" / "vllm-0.31.0+cpu.dist-info"
    dist.mkdir(parents=True, exist_ok=True)
    (dist / "METADATA").write_text(
        "Metadata-Version: 2.1\nName: vllm\nVersion: 0.31.0+cpu\n", encoding="utf-8"
    )
    (vllm_dir / "installation.json").write_text(
        json.dumps({"family": "vllm", "executable": str(vllm_py)}), encoding="utf-8"
    )
    (vllm_dir / MANAGED_ENGINE_RECEIPT_NAME).write_text(
        json.dumps(
            {
                "definition": MANAGED_ENGINE_DEFINITION,
                "family": "vllm",
                "version": "0.31.0+cpu",
                "install_mode": "managed_venv",
            }
        ),
        encoding="utf-8",
    )
    # 3. External binary wrapped by installation.json inside engines/ must be ignored.
    ext_bin = tmp_path / "homebrew" / "llama-server"
    _make_exec(ext_bin)
    ext_wrap = engines / "llama-cpp-upstream-1.1.0"
    ext_wrap.mkdir(parents=True)
    (ext_wrap / "installation.json").write_text(
        json.dumps({"family": "llama-cpp", "executable": str(ext_bin)}), encoding="utf-8"
    )

    code_basic, res_basic = asset_scan_app.execute(
        CommandRequest("assets scan", engine_roots=[engines])
    )
    assert code_basic == 0
    paths_basic = {e["path"] for e in res_basic.details["engines"]}
    assert paths_basic == {
        str(llama_bin.resolve()),
        str((vllm_dir / "installation.json").resolve()),
    }
    for item in res_basic.details["engines"]:
        assert set(item.keys()) == {"path", "receipt", "modified_ns"}

    # CLI flag --include-engine-meta returns normalized managed metadata.
    exit_code = cli_main(["assets", "scan", "--engine-root", str(engines), "--include-engine-meta"])
    assert exit_code == 0
    payload = json.loads(capsys.readouterr().out)
    by_path = {item["path"]: item for item in payload["details"]["engines"]}
    llama_meta = by_path[str(llama_bin.resolve())]
    assert llama_meta["family"] == "llama-cpp"
    assert llama_meta["version"] == "b12887"
    assert llama_meta["managed"] is True
    assert llama_meta["deletable"] is True

    vllm_meta = by_path[str((vllm_dir / "installation.json").resolve())]
    assert vllm_meta["family"] == "vllm"
    assert vllm_meta["version"] == "0.31.0+cpu"
    assert vllm_meta["install_mode"] == "managed_venv"
    assert vllm_meta["managed"] is True
    assert vllm_meta["deletable"] is True
    assert str((ext_wrap / "installation.json").resolve()) not in by_path

"""Unit tests for decoupled PolyStrata engine-only install and JSONL Strata Pack acquisition."""

from __future__ import annotations

import gzip
import io
import json
import os
from pathlib import Path
import stat
import sys
import tarfile
import zipfile

import pytest

from inferyard import cli
from inferyard.config.local_engines.polystrata_assets import discover_polystrata_lib_dirs
from inferyard.provisioning.polystrata_engine_only import (
    CUDA_13_WHEELS,
    prepare_polystrata_engine_only,
)
from inferyard.provisioning.polystrata_model_acquire import acquire_polystrata_model
from inferyard.provisioning.polystrata_progress import parse_setup_jsonl_line
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.transfer_progress import ProgressEmitter


def _make_tar_gz(path: Path, entries: list[tuple[str, str, bytes | str]]) -> Path:
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as pkg:
            for kind, name, payload in entries:
                info = tarfile.TarInfo(name)
                if kind == "symlink":
                    info.type = tarfile.SYMTYPE
                    info.linkname = str(payload)
                    pkg.addfile(info)
                else:
                    data = payload if isinstance(payload, bytes) else payload.encode("utf-8")
                    info.size = len(data)
                    info.mode = 0o755 if kind == "exec" else 0o644
                    pkg.addfile(info, io.BytesIO(data))
    path.write_bytes(buf.getvalue())
    return path


def _make_zip(path: Path, entries: dict[str, bytes]) -> Path:
    with zipfile.ZipFile(path, "w") as pkg:
        for name, data in entries.items():
            info = zipfile.ZipInfo(name)
            info.external_attr = (stat.S_IFREG | 0o755) << 16
            pkg.writestr(info, data)
    return path


def _fake_venv_creator(out_dir: Path, *, system: str = "Darwin") -> Path:
    venv = out_dir / ".venv"
    (venv / "pyvenv.cfg").parent.mkdir(parents=True, exist_ok=True)
    (venv / "pyvenv.cfg").write_text("home = /usr/bin\nversion = 3.12.0\n", encoding="utf-8")
    bin_dir = venv / ("Scripts" if system == "Windows" else "bin")
    bin_dir.mkdir(parents=True, exist_ok=True)
    py = bin_dir / ("python.exe" if system == "Windows" else "python")
    if system == "Windows":
        py.write_bytes(b"fake-python")
    else:
        py.write_text(f"#!{sys.executable}\nimport os, sys\nos.execv({sys.executable!r}, [{sys.executable!r}, *sys.argv[1:]])\n", encoding="utf-8")
        py.chmod(0o755)
    return py


def _base_source_archive(path: Path, setup_script: str = "print('ok')\n") -> Path:
    return _make_tar_gz(
        path,
        [
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/setup.py", setup_script),
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/serve/server.py", "print('srv')\n"),
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/requirements.txt", "numpy==2.5.3\n"),
        ],
    )


def _disk_ok(_path):
    class _Usage:
        free = 500 * 1024**3

    return _Usage()


def _disk_low(_path):
    class _Usage:
        free = 5 * 1024**3

    return _Usage()


def test_engine_only_installs_runtime_and_prebuilt_without_models(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    prebuilt_tar = _make_tar_gz(
        tmp_path / "strata-poly-macos-arm64.tar.gz",
        [
            ("exec", "strata-poly", b"#!/bin/sh\necho strata-poly\n"),
            ("file", "BUILD.json", json.dumps({"version": "v0.2.20-poly.9"}).encode("utf-8")),
        ],
    )
    out = tmp_path / "engines" / "polystrata-v0.2.20-poly.9"
    out.parent.mkdir(parents=True)
    data_dir = tmp_path / "models" / "polystrata-data"

    pip_calls: list[tuple[Path | None, tuple[str, ...]]] = []
    details = prepare_polystrata_engine_only(
        out,
        data_dir=data_dir,
        backend="metal",
        source=str(src_tar),
        prebuilt_source=str(prebuilt_tar),
        platform_info=("Darwin", "arm64"),
        macos_version="15.4",
        disk_usage_fn=_disk_ok,
        venv_creator=lambda p: _fake_venv_creator(p, system="Darwin"),
        pip_installer=lambda _py, req, extra: pip_calls.append((req, extra)),
    )

    assert details["engine_only"] is True
    assert details["ready_to_run"] is True
    assert details["version"] == "v0.2.20-poly.9"
    assert details["backend"] == "metal"
    assert Path(details["installation_path"]).is_file()
    assert (out / "terminal" / "engine-poly" / "strata-poly").is_file()
    assert data_dir.is_dir()
    assert len(pip_calls) == 1
    assert pip_calls[0][0] == out / "terminal" / "requirements.txt"
    assert pip_calls[0][1] == ()

    inst = json.loads(Path(details["installation_path"]).read_text(encoding="utf-8"))
    assert inst["family"] == "polystrata"
    assert inst["data_dir"] == str(data_dir.resolve())
    assert str((out / "terminal" / "engine-poly").resolve()) in inst["runtime_roots"]


def test_engine_only_linux_cuda_installs_wheels_and_discovers_lib_dirs(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    prebuilt_zip = _make_zip(
        tmp_path / "strata-poly-linux-x64-cuda13.zip",
        {
            "pkg/strata-poly": b"#!/bin/sh\n",
            "pkg/BUILD.json": json.dumps({"version": "0.2.20"}).encode("utf-8"),
        },
    )
    out = tmp_path / "engines" / "ps-linux"
    out.parent.mkdir(parents=True)
    pip_calls: list[tuple[Path | None, tuple[str, ...]]] = []

    def _linux_pip(py: Path, req: Path | None, extra: tuple[str, ...]) -> None:
        pip_calls.append((req, extra))
        nv_lib = py.parent.parent / "lib" / "python3.12" / "site-packages" / "nvidia" / "cublas" / "lib"
        nv_lib.mkdir(parents=True, exist_ok=True)
        (nv_lib / "libcublas.so.13").write_bytes(b"elf")

    details = prepare_polystrata_engine_only(
        out,
        data_dir=tmp_path / "data",
        backend="auto",
        source=str(src_tar),
        prebuilt_source=str(prebuilt_zip),
        platform_info=("Linux", "x64"),
        gpu_probe=lambda _sys: {"devices": [{"vendor": "nvidia", "driver_version": "580.65"}]},
        disk_usage_fn=_disk_ok,
        venv_creator=lambda p: _fake_venv_creator(p, system="Linux"),
        pip_installer=_linux_pip,
    )

    assert details["backend"] == "cuda"
    assert pip_calls[0][1] == CUDA_13_WHEELS
    target_exe = out / "terminal" / "engine-poly" / "strata-poly"
    lib_dirs = discover_polystrata_lib_dirs(
        details["installation"], target_exe, system="Linux", backend="cuda"
    )
    assert any(path.endswith("nvidia/cublas/lib") for path in lib_dirs)


def test_engine_only_rejects_missing_or_invalid_prebuilt(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    out_missing = tmp_path / "engines" / "missing-prebuilt"
    out_missing.parent.mkdir(parents=True)
    with pytest.raises(PreparationError, match="local_engine_polystrata_engine_missing"):
        prepare_polystrata_engine_only(
            out_missing,
            data_dir=tmp_path / "data",
            backend="metal",
            source=str(src_tar),
            prebuilt_source=None,
            platform_info=("Darwin", "arm64"),
            macos_version="15.4",
            disk_usage_fn=_disk_ok,
            venv_creator=lambda p: _fake_venv_creator(p, system="Darwin"),
        )
    assert not out_missing.exists()

    bad_prebuilt = _make_tar_gz(
        tmp_path / "bad.tar.gz", [("file", "README.md", b"no binary here\n")]
    )
    with pytest.raises(PreparationError, match="polystrata_runtime_invalid"):
        prepare_polystrata_engine_only(
            tmp_path / "engines" / "bad-prebuilt",
            data_dir=tmp_path / "data",
            backend="metal",
            source=str(src_tar),
            prebuilt_source=str(bad_prebuilt),
            platform_info=("Darwin", "arm64"),
            macos_version="15.4",
            disk_usage_fn=_disk_ok,
            venv_creator=lambda p: _fake_venv_creator(p, system="Darwin"),
            pip_installer=lambda *_a: None,
        )


def test_acquire_polystrata_model_streams_jsonl_and_canonicalizes_config(tmp_path: Path) -> None:
    if os.name == "nt":
        pytest.skip("POSIX wrapper python script used for fake venv")

    fake_setup = """
import json, os, sys
from pathlib import Path

args = sys.argv[1:]
assert "--output" in args and "jsonl" in args, args
data_dir = Path(args[args.index("--data-dir") + 1])
root = Path(__file__).resolve().parent.parent
print(json.dumps({"schema_version": 1, "event": "step", "title": "Download model"}), flush=True)
print(json.dumps({"schema_version": 1, "event": "progress", "label": "Q2_0.gguf", "done_bytes": 512, "total_bytes": 1024}), flush=True)
print("human stderr line", file=sys.stderr, flush=True)
build_dir = root / "engine" / "build-metal"
build_dir.mkdir(parents=True, exist_ok=True)
exe = build_dir / "strata"
exe.write_text("#!/bin/sh\\nexit 0\\n", encoding="utf-8")
exe.chmod(0o755)
pack = data_dir / "packs" / "q2_0"
pack.mkdir(parents=True, exist_ok=True)
cfg = {
    "exe": str(exe),
    "cwd": str(root / "engine"),
    "args": ["--pack", str(pack), "--max-context", "32768"],
    "model_name": "qwen3.8-flash-next-q2_0",
}
(root / "terminal" / "strata-q2_0.json").write_text(json.dumps(cfg), encoding="utf-8")
print(json.dumps({"schema_version": 1, "event": "done", "message": "installed"}), flush=True)
"""
    src_tar = _base_source_archive(tmp_path / "src.tar.gz", setup_script=fake_setup)
    prebuilt_tar = _make_tar_gz(
        tmp_path / "strata-poly.tar.gz",
        [("exec", "strata-poly", b"#!/bin/sh\nexit 0\n"), ("file", "BUILD.json", b'{"version":"0.2.20"}')],
    )
    out = tmp_path / "engines" / "polystrata-v0.2.20-poly.9"
    out.parent.mkdir(parents=True)
    data_dir = tmp_path / "models" / "polystrata-data"

    eng = prepare_polystrata_engine_only(
        out,
        data_dir=data_dir,
        backend="metal",
        source=str(src_tar),
        prebuilt_source=str(prebuilt_tar),
        platform_info=("Darwin", "arm64"),
        macos_version="15.4",
        disk_usage_fn=_disk_ok,
        venv_creator=lambda p: _fake_venv_creator(p, system="Darwin"),
        pip_installer=lambda *_a: None,
    )

    # Pre-existing earlier config in data_dir must not hijack model_config_path for the new model.
    existing_pack = data_dir / "packs" / "aaa"
    existing_pack.mkdir(parents=True, exist_ok=True)
    (data_dir / "strata-aaa.json").write_text(
        json.dumps(
            {
                "exe": str((out / "terminal" / "engine-poly" / "strata-poly").resolve()),
                "cwd": str(out),
                "args": ["--pack", str(existing_pack)],
                "model_name": "existing-aaa",
            }
        ),
        encoding="utf-8",
    )

    emitted: list[dict] = []

    class _CaptureEmitter(ProgressEmitter):
        def update(self, stage, downloaded, total, **kwargs):
            emitted.append({"stage": stage, "downloaded": downloaded, "total": total, **kwargs})

    with pytest.raises(PreparationError, match="polystrata_disk_insufficient"):
        acquire_polystrata_model(
            eng["installation_path"],
            family="qwen",
            model="Q2_0",
            platform_info=("Darwin", "arm64"),
            xcode_clt_check=lambda: True,
            disk_usage_fn=_disk_low,
        )

    res = acquire_polystrata_model(
        eng["installation_path"],
        family="qwen",
        model="Q2_0",
        context=32768,
        backend="metal",
        model_source="modelscope",
        emitter=_CaptureEmitter(enabled=True),
        platform_info=("Darwin", "arm64"),
        xcode_clt_check=lambda: True,
        disk_usage_fn=_disk_ok,
    )

    expected_cfg = (data_dir / "strata-q2_0.json").resolve()
    assert Path(res["model_config_path"]) == expected_cfg
    assert expected_cfg.is_file()
    assert not (out / "terminal" / "strata-q2_0.json").exists()
    assert any(
        ev["stage"] == "downloading_model" and ev["downloaded"] == 512 and ev["total"] == 1024
        for ev in emitted
    )
    refreshed = json.loads(Path(eng["installation_path"]).read_text(encoding="utf-8"))
    assert str((out / "engine" / "build-metal").resolve()) in refreshed["runtime_roots"]


def test_acquire_polystrata_model_surfaces_jsonl_error_detail(tmp_path: Path) -> None:
    if os.name == "nt":
        pytest.skip("POSIX wrapper python script used for fake venv")

    fail_setup = """
import json, sys
print(json.dumps({"schema_version": 1, "event": "error", "message": "mirror 503", "hint": "retry later"}), flush=True)
sys.exit(2)
"""
    src_tar = _base_source_archive(tmp_path / "src-fail.tar.gz", setup_script=fail_setup)
    prebuilt_tar = _make_tar_gz(
        tmp_path / "strata-poly-fail.tar.gz",
        [("exec", "strata-poly", b"#!/bin/sh\nexit 0\n")],
    )
    out = tmp_path / "engines" / "polystrata-fail"
    out.parent.mkdir(parents=True)
    eng = prepare_polystrata_engine_only(
        out,
        data_dir=tmp_path / "data-fail",
        backend="metal",
        source=str(src_tar),
        prebuilt_source=str(prebuilt_tar),
        platform_info=("Darwin", "arm64"),
        macos_version="15.4",
        disk_usage_fn=_disk_ok,
        venv_creator=lambda p: _fake_venv_creator(p, system="Darwin"),
        pip_installer=lambda *_a: None,
    )
    with pytest.raises(PreparationError) as exc_info:
        acquire_polystrata_model(
            eng["installation_path"],
            family="qwen",
            model="Q2_0",
            platform_info=("Darwin", "arm64"),
            xcode_clt_check=lambda: True,
            disk_usage_fn=_disk_ok,
        )
    assert exc_info.value.reason == "polystrata_setup_failed"
    assert exc_info.value.details["detail"] == "mirror 503 (retry later)"


def test_cli_help_exposes_decoupled_polystrata_commands_and_jsonl_parser(capsys) -> None:
    with pytest.raises(SystemExit) as e1:
        cli.main(["engine", "prepare-polystrata", "--help"])
    assert e1.value.code == 0
    out1 = capsys.readouterr().out
    assert "--engine-only" in out1 and "--prebuilt-source" in out1

    with pytest.raises(SystemExit) as e2:
        cli.main(["model", "acquire-polystrata", "--help"])
    assert e2.value.code == 0
    out2 = capsys.readouterr().out
    assert "--installation" in out2 and "--family" in out2 and "--model" in out2

    emitter = ProgressEmitter(enabled=False)
    stage, step, err, matched = parse_setup_jsonl_line(
        json.dumps({"schema_version": 1, "event": "error", "message": "disk full"}),
        "downloading_model",
        2,
        emitter,
    )
    assert matched is True and err == "disk full" and stage == "downloading_model" and step == 2

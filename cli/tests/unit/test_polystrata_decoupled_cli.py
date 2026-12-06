"""Unit tests for decoupled PolyStrata engine-only install and JSONL Strata Pack acquisition."""

from __future__ import annotations

import json
import os
import struct
from pathlib import Path
from types import SimpleNamespace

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
from tests.factories import make_fake_venv, write_json, write_tar_gz, write_zip

_FAKE_MACHO_ARM64 = struct.pack("<II", 0xFEEDFACF, 0x0100000C) + b"\x00" * 16
_FAKE_ELF_X64 = b"\x7fELF\x02\x01\x01" + b"\x00" * 9 + struct.pack("<HH", 2, 62) + b"\x00" * 8
_FAKE_ELF_X64_V2 = _FAKE_ELF_X64 + b"v2"
_FAKE_PE_X64 = b"MZ" + b"\x00" * 58 + struct.pack("<I", 64) + b"PE\x00\x00" + struct.pack("<H", 0x8664)
_LINUX_GPU = lambda _sys: {"devices": [{"vendor": "nvidia", "driver_version": "580.65"}]}
_DISK_OK = lambda _p: SimpleNamespace(free=500 * 1024**3)
_DISK_LOW = lambda _p: SimpleNamespace(free=5 * 1024**3)


def _base_source_archive(path: Path, setup_script: str = "print('ok')\n") -> Path:
    return write_tar_gz(
        path,
        [
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/setup.py", setup_script),
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/serve/server.py", "print('srv')\n"),
            ("file", "PolyStrata-v0.2.20-poly.9/terminal/requirements.txt", "numpy==2.5.3\n"),
        ],
    )


def _install_engine(
    out: Path,
    *,
    data_dir: Path,
    source: Path,
    prebuilt: Path | None,
    system: str = "Linux",
    backend: str | None = None,
    pip_installer=None,
    venv_creator=None,
    resume: bool = False,
) -> dict:
    is_mac = system == "Darwin"
    kwargs: dict = {
        "data_dir": data_dir,
        "backend": backend or ("metal" if is_mac else "cuda"),
        "source": str(source),
        "prebuilt_source": str(prebuilt) if prebuilt else None,
        "resume": resume,
        "platform_info": ("Darwin", "arm64") if is_mac else ("Linux", "x64"),
        "disk_usage_fn": _DISK_OK,
        "venv_creator": venv_creator or (lambda p: make_fake_venv(p, system=system)),
    }
    if pip_installer is not None:
        kwargs["pip_installer"] = pip_installer
    elif prebuilt is not None:
        kwargs["pip_installer"] = lambda *_a: None
    if is_mac:
        kwargs["macos_version"] = "15.4"
    else:
        kwargs["gpu_probe"] = _LINUX_GPU
    out.parent.mkdir(parents=True, exist_ok=True)
    return prepare_polystrata_engine_only(out, **kwargs)


def test_engine_only_installs_runtime_and_prebuilt_without_models(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    prebuilt_tar = write_tar_gz(
        tmp_path / "strata-poly-macos-arm64.tar.gz",
        [("exec", "strata-poly", _FAKE_MACHO_ARM64), ("file", "BUILD.json", json.dumps({"version": "v0.2.20-poly.9"}))],
    )
    out = tmp_path / "engines" / "polystrata-v0.2.20-poly.9"
    out.parent.mkdir(parents=True)
    data_dir = tmp_path / "models" / "polystrata-data"

    pip_calls: list[tuple[Path | None, tuple[str, ...]]] = []
    details = _install_engine(
        out, data_dir=data_dir, source=src_tar, prebuilt=prebuilt_tar, system="Darwin",
        pip_installer=lambda _py, req, extra: pip_calls.append((req, extra)),
    )

    assert details["engine_only"] is True and details["ready_to_run"] is True
    assert details["version"] == "v0.2.20-poly.9" and details["backend"] == "metal"
    assert Path(details["installation_path"]).is_file()
    assert (out / "terminal" / "engine-poly" / "strata-poly").is_file()
    assert data_dir.is_dir() and pip_calls == [(out / "terminal" / "requirements.txt", ())]
    inst = json.loads(Path(details["installation_path"]).read_text(encoding="utf-8"))
    assert inst["family"] == "polystrata" and inst["data_dir"] == str(data_dir.resolve())
    assert str((out / "terminal" / "engine-poly").resolve()) in inst["runtime_roots"]


def test_engine_only_linux_cuda_installs_wheels_and_discovers_lib_dirs(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    prebuilt_zip = write_zip(
        tmp_path / "strata-poly-linux-x64-cuda13.zip",
        {"pkg/strata-poly": _FAKE_ELF_X64, "pkg/BUILD.json": b'{"version": "0.2.20"}'},
        executable=True,
    )
    out = tmp_path / "engines" / "ps-linux"
    out.parent.mkdir(parents=True)
    pip_calls: list[tuple[Path | None, tuple[str, ...]]] = []

    def _linux_pip(py: Path, req: Path | None, extra: tuple[str, ...]) -> None:
        pip_calls.append((req, extra))
        nv_lib = py.parent.parent / "lib" / "python3.12" / "site-packages" / "nvidia" / "cublas" / "lib"
        nv_lib.mkdir(parents=True, exist_ok=True)
        (nv_lib / "libcublas.so.13").write_bytes(b"elf")

    details = _install_engine(
        out, data_dir=tmp_path / "data", source=src_tar, prebuilt=prebuilt_zip,
        system="Linux", backend="auto", pip_installer=_linux_pip,
    )
    assert details["backend"] == "cuda" and pip_calls[0][1] == CUDA_13_WHEELS
    lib_dirs = discover_polystrata_lib_dirs(
        details["installation"], out / "terminal" / "engine-poly" / "strata-poly",
        system="Linux", backend="cuda",
    )
    assert any(Path(path).as_posix().endswith("nvidia/cublas/lib") for path in lib_dirs)


def test_engine_only_rejects_wrong_platform_and_rolls_back_on_failure(tmp_path: Path) -> None:
    src_tar = _base_source_archive(tmp_path / "src.tar.gz")
    out_missing = tmp_path / "engines" / "missing-prebuilt"
    out_missing.parent.mkdir(parents=True)
    with pytest.raises(PreparationError, match="local_engine_polystrata_engine_missing"):
        _install_engine(out_missing, data_dir=tmp_path / "data", source=src_tar, prebuilt=None, system="Darwin")
    assert not out_missing.exists()

    linux_elf_tar = write_tar_gz(tmp_path / "strata-poly-linux-x64-cuda13.tar.gz", [("exec", "strata-poly", _FAKE_ELF_X64)])
    with pytest.raises(PreparationError, match="polystrata_runtime_invalid"):
        _install_engine(tmp_path / "engines" / "mac-bad-elf", data_dir=tmp_path / "data", source=src_tar, prebuilt=linux_elf_tar, system="Darwin")

    out = tmp_path / "engines" / "ps-linux-rollback"
    _install_engine(out, data_dir=tmp_path / "data-rb", source=src_tar, prebuilt=linux_elf_tar)
    bin_path = out / "terminal" / "engine-poly" / "strata-poly"
    venv_sentinel = out / ".venv" / "original-deps.marker"
    venv_sentinel.write_text("ok", encoding="utf-8")
    assert bin_path.read_bytes() == _FAKE_ELF_X64

    win_zip = write_zip(tmp_path / "strata-poly-windows-x64.zip", {"strata-poly.exe": _FAKE_PE_X64}, executable=True)
    with pytest.raises(PreparationError, match="polystrata_runtime_invalid"):
        _install_engine(out, data_dir=tmp_path / "data-rb", source=src_tar, prebuilt=win_zip, resume=True)
    assert bin_path.read_bytes() == _FAKE_ELF_X64 and venv_sentinel.is_file()

    v2_linux = write_tar_gz(tmp_path / "strata-poly-linux-x64-cuda13-v2.tar.gz", [("exec", "strata-poly", _FAKE_ELF_X64_V2)])
    if os.name != "nt":
        old_py = out / ".venv" / "bin" / "python"
        old_py.write_text('#!/bin/sh\necho "Python 3.9.0"\n', encoding="utf-8")
        old_py.chmod(0o755)
    recreated: list[Path] = []

    def _boom(*_a):
        raise PreparationError("polystrata_venv_failed", code=2)

    with pytest.raises(PreparationError, match="polystrata_venv_failed"):
        _install_engine(
            out, data_dir=tmp_path / "data-rb", source=src_tar, prebuilt=v2_linux, resume=True,
            venv_creator=lambda p: (recreated.append(p) or make_fake_venv(p, system="Linux")),
            pip_installer=_boom,
        )
    assert len(recreated) == 1 and bin_path.read_bytes() == _FAKE_ELF_X64 and venv_sentinel.is_file()


def test_acquire_polystrata_model_jsonl_preserves_user_config_and_env(tmp_path: Path) -> None:
    if os.name == "nt":
        pytest.skip("POSIX wrapper python script used for fake venv")

    fake_setup = """
import json, sys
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
cfg_path = root / "terminal" / "strata-q2_0.json"
cfg_path.write_text(json.dumps({"exe": str(exe), "cwd": str(root / "engine"), "args": ["--pack", str(pack), "--max-context", "32768"], "model_name": "qwen3.8-flash-next-q2_0"}), encoding="utf-8")
print(json.dumps({"schema_version": 1, "event": "done", "run_config": str(cfg_path)}), flush=True)
"""
    src_tar = _base_source_archive(tmp_path / "src.tar.gz", setup_script=fake_setup)
    prebuilt_tar = write_tar_gz(
        tmp_path / "strata-poly-linux-x64-cuda13.tar.gz",
        [("exec", "strata-poly", _FAKE_ELF_X64), ("file", "BUILD.json", b'{"version":"0.2.20"}')],
    )
    out = tmp_path / "engines" / "polystrata-v0.2.20-poly.9"
    out.parent.mkdir(parents=True)
    data_dir = tmp_path / "models" / "polystrata-data"

    eng = _install_engine(out, data_dir=data_dir, source=src_tar, prebuilt=prebuilt_tar)
    inst_file = Path(eng["installation_path"])
    inst_doc = json.loads(inst_file.read_text(encoding="utf-8"))
    inst_doc.update(environment={"CUDA_VISIBLE_DEVICES": "0"}, worker_environment={"OMP_NUM_THREADS": "4"}, version="v0.2.20-poly.9")
    write_json(inst_file, inst_doc)

    exe_str = str((out / "terminal" / "engine-poly" / "strata-poly").resolve())
    existing_pack = data_dir / "packs" / "aaa"
    existing_pack.mkdir(parents=True, exist_ok=True)
    write_json(data_dir / "strata-aaa.json", {"exe": exe_str, "cwd": str(out), "args": ["--pack", str(existing_pack)]})
    write_json(
        data_dir / "strata-q2_0.json",
        {"exe": exe_str, "cwd": str(out), "args": [], "sampling": {"temperature": 0.6}, "env": {"USER_OPT": "1"}},
        encoding="utf-8-sig",
    )

    emitted: list[dict] = []

    class _CaptureEmitter(ProgressEmitter):
        def update(self, stage, downloaded, total, **kwargs):
            emitted.append({"stage": stage, "downloaded": downloaded, "total": total, **kwargs})

    with pytest.raises(PreparationError, match="polystrata_disk_insufficient"):
        acquire_polystrata_model(eng["installation_path"], family="qwen", model="Q2_0", platform_info=("Linux", "x64"), disk_usage_fn=_DISK_LOW)

    res = acquire_polystrata_model(
        eng["installation_path"], family="qwen", model="Q2_0", context=32768, backend="cuda",
        model_source="modelscope", emitter=_CaptureEmitter(enabled=True),
        platform_info=("Linux", "x64"), disk_usage_fn=_DISK_OK,
    )
    expected_cfg = (data_dir / "strata-q2_0.json").resolve()
    assert Path(res["model_config_path"]) == expected_cfg
    assert not (out / "terminal" / "strata-q2_0.json").exists()
    merged_cfg = json.loads(expected_cfg.read_text(encoding="utf-8"))
    assert merged_cfg["sampling"] == {"temperature": 0.6} and merged_cfg["env"]["USER_OPT"] == "1"
    assert any(ev["stage"] == "downloading_model" and ev["downloaded"] == 512 and ev["total"] == 1024 for ev in emitted)
    refreshed = json.loads(inst_file.read_text(encoding="utf-8"))
    assert refreshed["environment"] == {"CUDA_VISIBLE_DEVICES": "0"}
    assert refreshed["worker_environment"] == {"OMP_NUM_THREADS": "4"}
    assert refreshed["version"] == "v0.2.20-poly.9"
    assert str((out / "engine" / "build-metal").resolve()) in refreshed["runtime_roots"]


def test_acquire_polystrata_model_error_fields_macos_stderr_and_no_stale_fallback(tmp_path: Path) -> None:
    if os.name == "nt":
        pytest.skip("POSIX wrapper python script used for fake venv")

    linux_fail = 'import json, sys\nprint(json.dumps({"schema_version": 1, "event": "error", "message": "not enough disk", "hint": "free space", "kind": "no_space", "path": "/data", "free_bytes": 100, "needed_bytes": 500}), flush=True)\nsys.exit(1)\n'
    eng_lin = _install_engine(
        tmp_path / "engines" / "ps-lin-err", data_dir=tmp_path / "data-lin-err",
        source=_base_source_archive(tmp_path / "src-lin.tar.gz", setup_script=linux_fail),
        prebuilt=write_tar_gz(tmp_path / "p-lin.tar.gz", [("exec", "strata-poly", _FAKE_ELF_X64)]),
    )
    with pytest.raises(PreparationError) as exc_lin:
        acquire_polystrata_model(eng_lin["installation_path"], family="qwen", model="Q2_0", platform_info=("Linux", "x64"), disk_usage_fn=_DISK_OK)
    assert exc_lin.value.details["detail"] == "not enough disk (free space)"
    assert exc_lin.value.details["error_kind"] == "no_space"
    assert exc_lin.value.details["free_bytes"] == 100
    assert exc_lin.value.details["needed_bytes"] == exc_lin.value.details["required_bytes"] == 500

    mac_fail = 'import sys\nassert "--output" not in sys.argv, sys.argv\nprint("fatal: network unreachable", file=sys.stderr, flush=True)\nsys.exit(2)\n'
    eng_mac = _install_engine(
        tmp_path / "engines" / "ps-mac-err", data_dir=tmp_path / "data-mac-err", system="Darwin",
        source=_base_source_archive(tmp_path / "src-mac.tar.gz", setup_script=mac_fail),
        prebuilt=write_tar_gz(tmp_path / "p-mac.tar.gz", [("exec", "strata-poly", _FAKE_MACHO_ARM64)]),
    )
    with pytest.raises(PreparationError) as exc_mac:
        acquire_polystrata_model(eng_mac["installation_path"], family="qwen", model="Q2_0", platform_info=("Darwin", "arm64"), xcode_clt_check=lambda: True, disk_usage_fn=_DISK_OK)
    assert exc_mac.value.details["detail"] == "fatal: network unreachable"

    out_noop, data_noop = tmp_path / "engines" / "ps-noop", tmp_path / "data-noop"
    eng_noop = _install_engine(
        out_noop, data_dir=data_noop, system="Darwin",
        source=_base_source_archive(tmp_path / "src-noop.tar.gz", setup_script="import sys; sys.exit(0)\n"),
        prebuilt=write_tar_gz(tmp_path / "p-noop.tar.gz", [("exec", "strata-poly", _FAKE_MACHO_ARM64)]),
    )
    (data_noop / "packs" / "old").mkdir(parents=True, exist_ok=True)
    write_json(
        data_noop / "strata-old.json",
        {"exe": str((out_noop / "terminal" / "engine-poly" / "strata-poly").resolve()), "cwd": str(out_noop), "args": ["--pack", str(data_noop / "packs" / "old")]},
    )
    with pytest.raises(PreparationError, match="polystrata_config_missing"):
        acquire_polystrata_model(eng_noop["installation_path"], family="qwen", model="Q2_0", platform_info=("Darwin", "arm64"), xcode_clt_check=lambda: True, disk_usage_fn=_DISK_OK)


def test_cli_help_exposes_decoupled_polystrata_commands_and_jsonl_parser(capsys) -> None:
    for argv, flags in (
        (["engine", "prepare-polystrata", "--help"], ("--engine-only", "--prebuilt-source")),
        (["model", "acquire-polystrata", "--help"], ("--installation", "--family", "--model")),
    ):
        with pytest.raises(SystemExit) as exc:
            cli.main(argv)
        assert exc.value.code == 0
        out = capsys.readouterr().out
        assert all(flag in out for flag in flags)

    parsed = parse_setup_jsonl_line(
        json.dumps({"schema_version": 1, "event": "error", "message": "disk full", "kind": "no_space"}),
        "downloading_model", 2, ProgressEmitter(enabled=False),
    )
    assert parsed.matched is True and parsed.error_detail == "disk full"
    assert parsed.error_meta == {"error_kind": "no_space"}

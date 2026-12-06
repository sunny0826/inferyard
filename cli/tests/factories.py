"""Shared test factories, archive/HTTP fakes, and node/engine builders for cli/tests."""

from __future__ import annotations

import asyncio
import gzip
import hashlib
import io
import json
import os
import socket
import stat
import struct
import sys
import tarfile
import time
import zipfile
from contextlib import contextmanager
from pathlib import Path
from types import SimpleNamespace

import httpx

from inferyard.bundles.registry import bundle_bytes
from inferyard.contracts.validation import json_bytes
from inferyard.matrix.preflight import GIB, Probes
from inferyard.platforms.identity import process_start_ticks


def sha256_hex(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def write_json(path: Path, payload: object, *, encoding: str = "utf-8") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(payload), encoding=encoding)
    return path


def write_executable(path: Path, payload: bytes | str = b"#!/bin/sh\nexit 0\n") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(payload) if isinstance(payload, bytes) else path.write_text(payload, encoding="utf-8")
    if os.name != "nt":
        path.chmod(0o755)
    return path


def venv_python(dest: Path, venv_name: str = "venv") -> Path:
    return dest / venv_name / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")


def write_dist_metadata(
    venv_root: Path, dist_name: str, pkg_name: str, version: str | None = None,
    *, py_ver: str = "python3.12", dist_version: str | None = None,
) -> Path:
    ver_tag = dist_version or version or "0.0.0"
    dist = venv_root / "lib" / py_ver / "site-packages" / f"{dist_name}-{ver_tag}.dist-info"
    dist.mkdir(parents=True, exist_ok=True)
    lines = ["Metadata-Version: 2.1", f"Name: {pkg_name}"]
    if version is not None:
        lines.append(f"Version: {version}")
    meta = dist / "METADATA"
    meta.write_text("\n".join(lines) + "\n", encoding="utf-8")
    return meta


def gguf_bytes(
    metadata: dict[str, str | int] | None = None, *, payload: bytes = b"tensors",
    arch: str | None = None, context_length: int | None = None,
    name: str | None = None, chat_template: str | None = None,
) -> bytes:
    meta: dict[str, str | int] = {}
    if name is not None:
        meta["general.name"] = name
    if arch is not None:
        meta["general.architecture"] = arch
    if context_length is not None and arch is not None:
        meta[f"{arch}.context_length"] = context_length
    if chat_template is not None:
        meta["tokenizer.chat_template"] = chat_template
    if metadata:
        meta.update(metadata)
    parts = [struct.pack("<4sIQQ", b"GGUF", 3, 1, len(meta))]
    for key, value in meta.items():
        kb = key.encode("utf-8")
        if isinstance(value, str):
            vb = value.encode("utf-8")
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<IQ", 8, len(vb)) + vb)
        else:
            parts.append(struct.pack("<Q", len(kb)) + kb + struct.pack("<II", 4, int(value)))
    parts.append(payload)
    return b"".join(parts)


def write_gguf(path: Path, metadata: dict[str, str | int] | None = None, **kwargs) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(gguf_bytes(metadata, **kwargs))
    return path


def write_bundle(path: Path, bundle_id: str = "zh-smoke") -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(bundle_bytes(bundle_id))
    return path


def write_installation(
    target: Path, family: str, executable: Path, *, version: str | None = None,
    working_directory: Path | None = None, runtime_roots: list[Path | str] | None = None,
    environment: dict[str, str] | None = None, extra: dict | None = None,
) -> Path:
    path = target if target.suffix == ".json" else target / "installation.json"
    work_dir = working_directory or path.parent
    roots = [str(r) for r in (runtime_roots if runtime_roots is not None else [work_dir])]
    doc: dict = {
        "schema_version": 3, "definition": "local-engine-installation.v1",
        "family": family, "executable": str(executable), "working_directory": str(work_dir),
        "runtime_roots": roots, "environment": dict(environment or {}),
    }
    if version is not None:
        doc["version"] = version
    if extra:
        doc.update(extra)
    return write_json(path, doc)


def tar_gz_bytes(entries: list[tuple]) -> bytes:
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as gz, tarfile.open(fileobj=gz, mode="w") as pkg:
        for entry in entries:
            if len(entry) == 3 and isinstance(entry[1], bytes) and isinstance(entry[2], int):
                name, data, mode = entry
                info = tarfile.TarInfo(name)
                info.size, info.mode = len(data), mode
                pkg.addfile(info, io.BytesIO(data))
                continue
            kind, name, *rest = entry
            info = tarfile.TarInfo(name)
            if kind == "dir":
                info.type, info.mode = tarfile.DIRTYPE, rest[0] if rest else 0o755
                pkg.addfile(info)
            elif kind in ("symlink", "hardlink"):
                info.type = tarfile.SYMTYPE if kind == "symlink" else tarfile.LNKTYPE
                info.linkname = str(rest[0])
                pkg.addfile(info)
            elif kind == "fifo":
                info.type = tarfile.FIFOTYPE
                pkg.addfile(info)
            else:
                raw = rest[0]
                data = raw if isinstance(raw, bytes) else str(raw).encode("utf-8")
                info.size = len(data)
                info.mode = rest[1] if len(rest) > 1 else (0o755 if kind == "exec" else 0o644)
                pkg.addfile(info, io.BytesIO(data))
    return buf.getvalue()


def write_tar_gz(path: Path, entries: list[tuple]) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(tar_gz_bytes(entries))
    return path


def zip_bytes(entries: dict[str, bytes | dict], *, executable: bool = False) -> bytes:
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as pkg:
        for name, spec in entries.items():
            info = zipfile.ZipInfo(name)
            if isinstance(spec, dict):
                info.external_attr = spec["attr"]
                pkg.writestr(info, spec["data"])
            else:
                if executable:
                    info.external_attr = (stat.S_IFREG | 0o755) << 16
                pkg.writestr(info, spec)
    return buf.getvalue()


def write_zip(path: Path, entries: dict[str, bytes | dict], *, executable: bool = False) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(zip_bytes(entries, executable=executable))
    return path


class FakeHTTPResponse:
    def __init__(
        self, body: bytes | dict, *, status_code: int = 200,
        headers: dict[str, str] | None = None, url: str = "", split_chunks: bool = True,
    ) -> None:
        self._body = body if isinstance(body, bytes) else json.dumps(body).encode("utf-8")
        self.status_code = status_code
        hdrs = dict(headers or {})
        hdrs.setdefault("content-length", str(len(self._body)))
        self.headers = httpx.Headers(hdrs)
        self.url = url
        self._split = split_chunks

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False

    def iter_raw(self):
        if self._split and len(self._body) > 1:
            mid = len(self._body) // 2
            yield self._body[:mid]
            yield self._body[mid:]
        else:
            yield self._body

    def iter_bytes(self, chunk_size: int = 65536):
        yield self._body


class FakeHTTPClient:
    def __init__(self, routes: dict[str, object]) -> None:
        self.routes = routes
        self.cookies = SimpleNamespace(clear=lambda: None)

    def __enter__(self):
        return self

    def __exit__(self, *_args):
        return False

    @contextmanager
    def stream(self, _method: str, url: str, *, headers=None):
        item = self.routes[url]
        if isinstance(item, Exception):
            raise item
        yield item if isinstance(item, FakeHTTPResponse) else FakeHTTPResponse(item)


def ephemeral_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as listener:
        listener.bind(("127.0.0.1", 0))
        return int(listener.getsockname()[1])


def patch_platform(monkeypatch, system: str, machine: str | None = None, *, ac_online: bool | None = True) -> None:
    arch = machine or ("arm64" if system == "Darwin" else ("AMD64" if system == "Windows" else "x86_64"))
    monkeypatch.setattr("platform.system", lambda: system)
    monkeypatch.setattr("platform.machine", lambda: arch)
    monkeypatch.setattr(
        "inferyard.config.local_engines.candidate.environment_snapshot",
        lambda: {"ac_online": ac_online},
    )


def create_strata_layout(
    root: Path, engine_platform: str = "0.1.74-macos-arm64-metal", *,
    windows: bool = False, with_build_json: bool = True, with_vision: bool = False,
) -> tuple[Path, Path, Path]:
    terminal = root / "terminal" / "0.1.74"
    (terminal / "serve").mkdir(parents=True, exist_ok=True)
    (terminal / "serve" / "server.py").write_text("# server\n", encoding="utf-8")
    (terminal / "setup.py").write_text("# setup\n", encoding="utf-8")
    python = write_executable(terminal / "python" / ("python.exe" if windows else "bin/python3"), b"python")
    suffix = ".exe" if windows else ""
    eng_dir = root / "components" / "shapes" / "q4_lite" / "engine" / engine_platform
    engine = write_executable(eng_dir / f"strata{suffix}", b"engine")
    write_executable(eng_dir / f"strata-q4-lite{suffix}", b"q4-lite")
    if with_vision:
        write_executable(eng_dir / f"strata-vision{suffix}", b"vision")
    if with_build_json:
        write_json(eng_dir / "BUILD.json", {"version": "0.1.74", "backend": "metal"})
    (root / "Strata-data" / "models").mkdir(parents=True, exist_ok=True)
    return python, engine, terminal


def create_polystrata_layout(
    root: Path, *, windows: bool = False, data_dir: Path | None = None,
    build_json: dict | None = None, build_name: str = "BUILD.json",
) -> tuple[Path, Path, Path, Path | None]:
    serve_base = root / "terminal" if windows else root
    (serve_base / "serve").mkdir(parents=True, exist_ok=True)
    (serve_base / "serve" / "server.py").write_text("print('strata server')\n", encoding="utf-8")
    (serve_base / "setup.py").write_text("print('setup')\n", encoding="utf-8")
    venv_dir = root / ".venv"
    venv_dir.mkdir(parents=True, exist_ok=True)
    (venv_dir / "pyvenv.cfg").write_text("home = /usr/bin\ninclude-system-site-packages = false\n", encoding="utf-8")
    exe = write_executable(
        venv_dir / ("Scripts/python.exe" if windows else "bin/python"),
        b"MZ-synthetic-python" if windows else b"#!/bin/sh\n",
    )
    engine_bin = write_executable(
        serve_base / "engine-poly" / ("strata-poly.exe" if windows else "strata-poly"),
        b"MZ-synthetic-strata-poly" if windows else b"synthetic-engine-binary",
    )
    cu13_bin: Path | None = None
    if windows:
        cu13_bin = venv_dir / "Lib" / "site-packages" / "nvidia" / "cu13" / "bin" / "x86_64"
        cu13_bin.mkdir(parents=True, exist_ok=True)
        (cu13_bin / "cudart64_13.dll").write_bytes(b"MZ-cudart")
        (cu13_bin / "cublas64_13.dll").write_bytes(b"MZ-cublas")
    else:
        write_executable(serve_base / "engine" / "strata", b"synthetic-engine-binary")
    if build_json is not None:
        write_json(engine_bin.parent / build_name, build_json)
    (data_dir or (root / "data")).mkdir(parents=True, exist_ok=True)
    return root, exe, engine_bin, cu13_bin


def candidate_request(
    *, installation: Path, model_path: Path, out: Path, output_root: Path,
    bundle_path: Path = Path("zh-core"), context_size: int | None = 16384,
    served_model: str | None = None, port: int = 48857, reasoning_mode: str | None = None, **extra,
) -> SimpleNamespace:
    fields: dict = {
        "installation": installation, "model_path": model_path,
        "bundle_path": bundle_path, "bundle_paths": [bundle_path],
        "out": out, "out_paths": [out], "output_root": output_root,
        "context_size": context_size, "served_model": served_model, "port": port,
        "server_pid": None, "model_repo": None, "model_revision": None,
        "max_tokens": None, "timeout_seconds": None, "prompt_cache": None,
        "reasoning_mode": reasoning_mode, "backend": None,
    }
    fields.update(extra)
    return SimpleNamespace(**fields)


def write_built_installation(path: Path, family: str, executable: Path, **kwargs) -> Path:
    from inferyard.platforms.local_engines.detect import build_installation

    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(json_bytes(build_installation(family, executable, **kwargs)))
    return path


class FakeSupervisor:
    def __init__(
        self, records: list[dict] | None = None, *,
        default_sid: str = "temp-svc-1", default_port: int = 48871, status: str | None = None,
    ) -> None:
        self.services: dict[str, dict] = {}
        self.started_calls: list[dict] = []
        self.stopped_ids: list[str] = []
        self._default_sid, self._default_port = default_sid, default_port
        self._pid = os.getpid()
        self._ticks = process_start_ticks(self._pid)
        for idx, rec in enumerate(records or ()):
            self.services[str(rec.get("service_id") or f"svc-{idx}")] = dict(rec)
        if status is not None:
            self.services["s"] = {"service_id": "s", "status": status}

    def seed_running(self, service_id: str, port: int = 48870) -> None:
        self.services[service_id] = {
            "service_id": service_id, "status": "running", "state": "running",
            "port": port, "pid": self._pid, "start_ticks": self._ticks,
        }

    async def start(self, params: dict) -> dict:
        self.started_calls.append(params)
        sid = self._default_sid
        port = int(params.get("port") or self._default_port)
        rec = {
            "service_id": sid, "status": "running", "state": "running",
            "port": port, "pid": self._pid, "start_ticks": self._ticks,
        }
        self.services[sid] = rec
        return dict(rec)

    async def stop(self, service_id: str, **_kwargs) -> dict:
        self.stopped_ids.append(service_id)
        if service_id in self.services:
            self.services[service_id]["status"] = "stopped"
        return {"service_id": service_id, "status": "stopped"}

    def endpoint(self, service_id: str) -> dict:
        rec = self.services[service_id]
        if rec.get("status") != "running":
            raise ValueError("service_not_running")
        return {"url": f"http://127.0.0.1:{rec['port']}", "server_pid": rec["pid"], "process_start_ticks": rec["start_ticks"]}

    def list(self) -> list[dict]:
        return list(self.services.values())


class FakeJobs:
    def __init__(self, active: bool = False, items: list[dict] | None = None) -> None:
        self.active = active
        self._items = list(items or ())

    def has_active_jobs(self) -> bool:
        return self.active

    def list(self) -> list[dict]:
        return list(self._items)


def fake_service_plan(
    *, argv: list[str] | None = None, port: int = 48871, family: str = "llama-cpp",
    adapter: str = "local_openai_v1", model_path: str = "/srv/models/m.gguf",
    context_size: int = 8192, working_directory: Path | str | None = None,
) -> dict:
    plan: dict = {
        "argv": list(argv or ["llama-server", "-m", "m.gguf"]),
        "endpoint": f"http://127.0.0.1:{port}", "family": family, "adapter": adapter,
        "model_path": model_path, "context_size": context_size,
    }
    if working_directory is not None:
        plan["working_directory"] = str(working_directory)
        plan["environment"] = {}
    return plan


async def wait_until(predicate, *, timeout: float = 5.0, interval: float = 0.05) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if predicate():
            return
        await asyncio.sleep(interval)


def make_matrix_probes(ram_gib: float = 16, names=frozenset(), dirty: bool = False) -> Probes:
    return Probes(
        host_dirty=lambda: dirty, available_ram=lambda: int(ram_gib * GIB),
        free_vram=lambda: None, process_names=lambda: set(names), sleep=lambda _s: None,
    )


def make_fake_venv(out_dir: Path, *, system: str = "Darwin") -> Path:
    venv = out_dir / ".venv"
    (venv / "pyvenv.cfg").parent.mkdir(parents=True, exist_ok=True)
    (venv / "pyvenv.cfg").write_text("home = /usr/bin\nversion = 3.12.0\n", encoding="utf-8")
    bin_dir = venv / ("Scripts" if system == "Windows" else "bin")
    py = bin_dir / ("python.exe" if system == "Windows" else "python")
    if system == "Windows":
        write_executable(py, b"fake-python")
    else:
        script = f"#!{sys.executable}\nimport os, sys\nos.execv({sys.executable!r}, [{sys.executable!r}, *sys.argv[1:]])\n"
        write_executable(py, script)
    return py

"""Wave 3 regression tests: adapters, safety, provisioning, platforms, and dev tools."""

from __future__ import annotations

import asyncio
import json
import os
import socket
import sys
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.adapters.lab_generation import GenerationDecoder
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.adapters.prism import PrismAdapter
from inferyard.errors import PreflightError
from inferyard.platforms import asset_cleanup, engine_fit, engine_fit_windows, identity
from inferyard.platforms.gpu_memory_nvidia import parse_compute_apps
from inferyard.platforms.local_engines import service as local_service
from inferyard.platforms.windows_api import _long_path
from inferyard.provisioning.polystrata_archive import has_extracted_polystrata_files
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.range_window import (
    ProgressContext,
    _fetch_range_worker,
    _WindowCoordinator,
)
from inferyard.provisioning.system_proxy import _token_to_mount_patterns
from inferyard.runtime.safety import SafetyGuard


def test_lab_generation_accepts_nullable_openai_fields_and_reasoning_fallback():
    dec = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    payload = {
        "error": None,
        "choices": [
            {
                "index": 0,
                "message": {"content": "answer", "reasoning": None, "reasoning_content": "thought"},
                "finish_reason": "stop",
            }
        ],
        "usage": {
            "prompt_tokens": 10,
            "completion_tokens": 4,
            "total_tokens": 14,
            "prompt_tokens_details": None,
            "completion_tokens_details": {"reasoning_tokens": None},
        },
    }
    dec.feed(json.dumps(payload).encode("utf-8"), observed_ns=5)
    res = dec.finish(observed_ns=10)
    assert res["reasoning"] == "thought"
    assert res["content"] == "answer"
    assert res["prompt_tokens"] == 10

    req_id, inst_id = "a" * 32, "b" * 32
    dec_null_usage = GenerationDecoder(req_id, inst_id, streaming=False, t_send_ns=1)
    dec_null_usage.feed(
        json.dumps(
            {
                "lab_request_id": req_id,
                "lab_server_instance_id": inst_id,
                "error": None,
                "usage": None,
                "choices": [{"index": 0, "message": {"content": "ok"}, "finish_reason": "stop"}],
            }
        ).encode("utf-8"),
        observed_ns=5,
    )
    assert dec_null_usage.finish(observed_ns=6)["content"] == "ok"


def test_prism_verify_properties_uses_last_flag_and_equals_syntax(monkeypatch, tmp_path: Path):
    tpl = tmp_path / "chat.jinja"
    tpl.write_text("{{ messages }}", encoding="utf-8")
    adapter = PrismAdapter("http://127.0.0.1:8080")
    adapter.build_info = "custom-build"

    async def fake_management(_path):
        return {
            "build_info": "custom-build",
            "total_slots": 1,
            "default_generation_settings": {"n_ctx": 4096},
            "model_path": "/m.gguf",
            "chat_template": "{{ messages }}",
        }

    monkeypatch.setattr(adapter, "management", fake_management)
    monkeypatch.setattr("inferyard.adapters.prism.matches_template", lambda *_a, **_k: True)
    base_cfg = {
        "engine": {
            "release": "r1",
            "backend": "cuda",
            "startup_args": [
                "--gpu-layers=99",
                "--threads=8",
                "--threads-batch=8",
                "--reasoning=off",
                "--cache-ram",
                "0",
                "--no-cache-prompt",
                "--no-cache-idle-slots",
            ],
        },
        "conditions": {
            "context_size": 4096,
            "threads": 8,
            "threads_batch": 8,
            "cache_policy": "disabled",
        },
        "generation": {"reasoning_mode": "off"},
        "model": {"local_path": "/m.gguf", "template_path": str(tpl)},
    }
    asyncio.run(adapter.verify_properties(base_cfg))

    bypass_cfg = json.loads(json.dumps(base_cfg))
    bypass_cfg["engine"]["startup_args"].extend(["-ngl", "0"])
    with pytest.raises(PreflightError):
        asyncio.run(adapter.verify_properties(bypass_cfg))


def test_safety_guard_honors_environment_admission_policy():
    policy = {"check_environment": True, "max_external_cpu_percent": None}
    config = {
        "conditions": {
            "ac_online": True,
            "profile": "performance",
            "governor": "performance",
            "epp": "performance",
        },
        "endpoint": {"server_pid": 1, "process_start_ticks": 1},
    }
    env = {
        "platform": "Linux",
        "ac_online": True,
        "profile": "balanced",
        "governor": "powersave",
        "epp": "balance_power",
    }
    sensors = SimpleNamespace(sources=[], collect=lambda *_a: [], metadata=lambda: {})
    guard = SafetyGuard(
        policy,
        config,
        lambda: env,
        sensors=sensors,
        environment_admission={"required_fields": ["ac_online"]},
    )
    guard.check()


def test_range_worker_rejects_mismatched_total_or_etag():
    sent_headers = []

    class FakeResp:
        def __init__(self, headers):
            self.status_code = 206
            self.headers = headers
            self.url = "https://cdn.example/model.gguf"

        def __enter__(self):
            return self

        def __exit__(self, *args):
            return False

        def iter_bytes(self, chunk_size=65536):
            yield b"abcd"

    class FakeClient:
        def __init__(self, resp_headers):
            self.resp_headers = resp_headers

        def stream(self, _method, _url, headers=None):
            sent_headers.append(dict(headers or {}))
            return FakeResp(self.resp_headers)

    progress = ProgressContext(
        emitter=None, base_offset=0, reported_total=100, stage="dl", step=1, step_total=1, detail="m"
    )
    coord = _WindowCoordinator(
        source_url="https://origin.example/model.gguf",
        initial_direct_url=None,
        base_headers={},
        committed_ref=[0],
        progress=progress,
        total_bytes=100,
        expected_etag='"v1"',
        if_range='"v1"',
    )
    _fetch_range_worker(
        FakeClient({"content-range": "bytes 0-3/200", "etag": '"v1"'}),
        coord,
        1,
        0,
        3,
        "download_incomplete",
    )
    assert isinstance(coord.first_error, PreparationError)
    assert sent_headers[0]["If-Range"] == '"v1"'

    coord_etag = _WindowCoordinator(
        source_url="https://origin.example/model.gguf",
        initial_direct_url=None,
        base_headers={},
        committed_ref=[0],
        progress=progress,
        total_bytes=100,
        expected_etag='"v1"',
        if_range='"v1"',
    )
    _fetch_range_worker(
        FakeClient({"content-range": "bytes 0-3/100", "etag": '"v2"'}),
        coord_etag,
        1,
        0,
        3,
        "download_incomplete",
    )
    assert isinstance(coord_etag.first_error, PreparationError)


def test_polystrata_missing_terminal_returns_false_without_crash(tmp_path: Path):
    assert has_extracted_polystrata_files(tmp_path) is False


def test_local_service_asset_key_and_dual_stack_listener():
    base = {
        "engine": {
            "family": "polystrata",
            "installation_path": "/eng",
            "installation_sha256": "a" * 64,
            "polystrata_config_path": "/cfg1.json",
            "polystrata_config_sha256": "b" * 64,
            "environment": {"A": "1"},
        },
        "model": {"local_path": "/m", "kind": "dir", "template_path": "/t", "template_sha256": "c" * 64},
        "conditions": {"context_size": 4096},
    }
    other_ctx = json.loads(json.dumps(base))
    other_ctx["conditions"]["context_size"] = 8192
    other_env = json.loads(json.dumps(base))
    other_env["engine"]["environment"]["A"] = "2"
    assert local_service._asset_key(base) != local_service._asset_key(other_ctx)
    assert local_service._asset_key(base) != local_service._asset_key(other_env)

    fake_psutil = SimpleNamespace(
        Error=RuntimeError,
        CONN_LISTEN="LISTEN",
        net_connections=lambda kind="tcp": [
            SimpleNamespace(status="LISTEN", pid=42, family=socket.AF_INET, laddr=SimpleNamespace(ip="127.0.0.1", port=8080)),
            SimpleNamespace(status="LISTEN", pid=42, family=socket.AF_INET6, laddr=SimpleNamespace(ip="::", port=8080)),
        ],
    )
    assert local_service._psutil_listener_identity(fake_psutil, None, 42, "127.0.0.1", 8080) == "tcp://127.0.0.1:8080/pid:42"


def test_windows_listener_accepts_dual_stack_v6_wildcard(monkeypatch):
    fake_psutil = SimpleNamespace(
        CONN_LISTEN="LISTEN",
        net_connections=lambda kind="tcp": [
            SimpleNamespace(status="LISTEN", pid=77, family=socket.AF_INET6, laddr=SimpleNamespace(ip="::", port=8080)),
        ],
    )
    monkeypatch.setattr(engine_fit_windows, "psutil", fake_psutil)
    assert engine_fit_windows._listener(77, "127.0.0.1", 8080) == "windows:tcp:127.0.0.1:8080:pid:77"


def test_linux_verify_listener_falls_back_to_dual_stack_tcp6_and_rejects_v4_conflict(tmp_path: Path):
    pid_dir = tmp_path / "99"
    (pid_dir / "fd").mkdir(parents=True)
    (pid_dir / "net").mkdir(parents=True)
    os.symlink("socket:[12345]", pid_dir / "fd" / "3")
    (pid_dir / "net" / "tcp").write_text("sl local_address rem_address st\n", encoding="utf-8")
    (pid_dir / "net" / "tcp6").write_text(
        "sl local_address rem_address st tx rx tr tm retrnsmt uid timeout inode\n"
        "0: 00000000000000000000000000000000:1F90 00000000000000000000000000000000:0000 0A 00:00 00:00 0 0 0 12345\n",
        encoding="utf-8",
    )
    assert identity.verify_listener(99, "127.0.0.1", 8080, proc_root=tmp_path) == "12345"
    assert engine_fit._listener(99, "127.0.0.1", 8080, tmp_path) == "12345"

    # If another process owns an IPv4 listener on 127.0.0.1:8080, pid's [::]:8080 socket must NOT
    # verify the IPv4 endpoint.
    (pid_dir / "net" / "tcp").write_text(
        "sl local_address rem_address st tx rx tr tm retrnsmt uid timeout inode\n"
        "0: 0100007F:1F90 00000000:0000 0A 00:00 00:00 0 0 0 99999\n",
        encoding="utf-8",
    )
    with pytest.raises(PreflightError, match="endpoint_pid_mismatch"):
        identity.verify_listener(99, "127.0.0.1", 8080, proc_root=tmp_path)


def test_cached_hash_file_distinguishes_hardlinks(tmp_path: Path):
    a = tmp_path / "a.bin"
    b = tmp_path / "b.bin"
    a.write_bytes(b"hello")
    os.link(a, b)
    id_a = identity.cached_hash_file(a)
    id_b = identity.cached_hash_file(b)
    assert id_a.path == str(a.resolve())
    assert id_b.path == str(b.resolve())
    assert id_a.path != id_b.path


def test_delete_asset_safely_blocks_symlinked_ancestor_and_reparse(monkeypatch, tmp_path: Path):
    root = tmp_path / "models"
    real_sub = root / "real"
    real_sub.mkdir(parents=True)
    victim = real_sub / "keep.gguf"
    victim.write_bytes(b"123")
    link_dir = root / "alias"
    os.symlink(real_sub, link_dir)

    with pytest.raises(ValueError, match="asset_delete_symlink_refused"):
        asset_cleanup.delete_asset_safely(link_dir / "keep.gguf", allowed_roots=[root])
    assert victim.exists()

    monkeypatch.setattr(asset_cleanup, "is_reparse", lambda _st: True)
    with pytest.raises(ValueError, match="asset_delete_symlink_refused"):
        asset_cleanup.delete_asset_safely(victim, allowed_roots=[root])
    assert victim.exists()


def test_windows_long_path_normalizes_dotdot():
    out = _long_path(Path("/a/b/../c/file.bin"))
    assert ".." not in out


def test_system_proxy_rejects_malformed_ipv6_brackets():
    assert _token_to_mount_patterns("[bad]") == ()
    assert _token_to_mount_patterns("[fe80::1%eth0]") == ()
    assert _token_to_mount_patterns("[::1]:8080") == ("all://[::1]:8080",)


def test_gpu_memory_nvidia_rejects_nan_and_inf():
    assert parse_compute_apps("10, NaN\n", {10}) == (None, "invalid_memory_value")
    assert parse_compute_apps("10, inf\n", {10}) == (None, "invalid_memory_value")


def test_dev_process_permission_error_returns_none(monkeypatch):
    tools_dir = str(Path(__file__).resolve().parents[3] / "tools")
    if tools_dir not in sys.path:
        sys.path.insert(0, tools_dir)
    import dev_process

    monkeypatch.setattr(os, "kill", lambda _pid, _sig: (_ for _ in ()).throw(PermissionError("denied")))
    assert dev_process._process_identity_macos(999999) is None

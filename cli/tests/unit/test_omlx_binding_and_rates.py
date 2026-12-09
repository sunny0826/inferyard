"""Unit and real-subprocess tests for oMLX process binding, L06 native prefill rate, and engine-fit scope."""

from __future__ import annotations

import asyncio
import json
import platform
import shlex
import socket
import subprocess
import sys
import time
from copy import deepcopy
from pathlib import Path, PureWindowsPath
from types import SimpleNamespace

import httpx
import pytest

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.adapters.local_engines.protocol import omlx_models_status, service
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.config import engine_fit
from inferyard.config.local_engines import candidate, launch
from inferyard.contracts.engine_profiles import DIAGNOSTIC_ENGINES
from inferyard.contracts.engine_timing import OMLX_DEFINITION, capture_timings, engine_rates
from inferyard.contracts.validation import json_bytes
from inferyard.errors import ContractError, EvidenceError, PreflightError
from inferyard.evidence.local_engines import _bound
from inferyard.platforms.identity import hash_file, process_start_ticks
from inferyard.platforms.local_engines import detect
from inferyard.platforms.local_engines.installation import freeze_installation
from inferyard.platforms.local_engines.service import bind_service, verify_bound_service
from inferyard.platforms.local_engines.startup import validate_startup
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import candidate_request, patch_platform, write_executable, write_installation, write_json

_FAKE_OMLX_CLI = """\
import json, os, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

args = sys.argv[1:]
model_dir = args[args.index("--model-dir") + 1]
port = int(args[args.index("--port") + 1])
model_id = os.path.basename(model_dir.rstrip("/"))
try:
    from setproctitle import setproctitle

    setproctitle("omlx-server")
except ImportError:
    pass

class Handler(BaseHTTPRequestHandler):
    def log_message(self, _fmt, *_a):
        return

    def _send(self, code, payload):
        body = json.dumps(payload).encode("utf-8")
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        if self.path == "/v1/models":
            self._send(200, {"data": [{"id": model_id}]})
        elif self.path == "/health":
            self._send(200, {"status": "healthy", "pid": os.getpid()})
        elif self.path == "/api/status":
            self._send(200, {"status": "ok", "version": "0.2.15", "active_requests": 0, "waiting_requests": 0, "models_loading": 0})
        elif self.path == "/v1/models/status":
            self._send(200, {"models": [{"id": model_id, "model_path": model_dir}]})
        else:
            self._send(404, {"error": "not_found"})

ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
"""


def _free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def _wait_tcp(port: int, timeout: float = 5.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.1):
                return
        except OSError:
            time.sleep(0.05)
    raise AssertionError(f"test server did not listen on 127.0.0.1:{port}")


def _write_minimal_model_dir(model_dir: Path) -> Path:
    model_dir.mkdir(parents=True, exist_ok=True)
    write_json(model_dir / "config.json", {"model_type": "qwen3", "max_position_embeddings": 8192})
    write_json(model_dir / "tokenizer_config.json", {"chat_template": "{{ messages }}"})
    (model_dir / "model.safetensors").write_bytes(b"weights")
    return model_dir


@pytest.mark.skipif(
    platform.system() != "Darwin" or platform.machine() != "arm64",
    reason="Real Darwin arm64 oMLX process binding test",
)
def test_real_omlx_cli_shim_subprocess_binds_verifies_and_discovers(tmp_path: Path) -> None:
    """Real #!/bin/sh omlx-cli exec'ing python -m omlx.cli passes bind, verify, and live discover."""
    model_dir = _write_minimal_model_dir(tmp_path / "Qwen3-4B-MLX")
    app_dir = tmp_path / "oMLX.app" / "Contents" / "MacOS"
    site_dir = tmp_path / "site"
    (site_dir / "omlx").mkdir(parents=True)
    (site_dir / "omlx" / "__init__.py").write_text("", encoding="utf-8")
    (site_dir / "omlx" / "cli.py").write_text(_FAKE_OMLX_CLI, encoding="utf-8")

    shim = write_executable(
        app_dir / "omlx-cli",
        (
            "#!/bin/sh\n"
            f"export PYTHONPATH={shlex.quote(str(site_dir))}\n"
            f"exec {shlex.quote(sys.executable)} -m omlx.cli \"$@\"\n"
        ),
    )
    declaration = detect.build_installation("omlx", shim)
    runtime = freeze_installation(declaration)
    runtime_path = tmp_path / "runtime.json"
    runtime_path.write_bytes(json_bytes(runtime))
    runtime_id = hash_file(runtime_path)

    template_path = tmp_path / "chat-template.jinja"
    template_path.write_text("{{ messages }}", encoding="utf-8")
    template_id = hash_file(template_path)

    port = _free_port()
    omlx_base = tmp_path / "omlx-base"
    omlx_base.mkdir()
    startup_args, cwd = launch.startup(
        declaration,
        model_dir.resolve(),
        model_dir.name,
        4096,
        port,
        options=launch.StartupOptions(omlx_base_path=omlx_base, standalone=False),
    )
    assert startup_args[0] == "serve"

    proc = subprocess.Popen([str(shim), *startup_args], cwd=cwd)
    try:
        _wait_tcp(port)
        start_ticks = process_start_ticks(proc.pid)
        config = {
            "schema_version": 3,
            "definition": "local-engine-config.v1",
            "engine": {
                "adapter": "local_openai_v1",
                "family": "omlx",
                "backend": "metal",
                "installation_path": str(runtime_path),
                "installation_sha256": runtime_id.sha256,
                "startup_args": startup_args,
                "working_directory": cwd,
                "environment": declaration["environment"],
                "served_model": model_dir.name,
            },
            "model": {
                "kind": "directory",
                "local_path": str(model_dir.resolve()),
                "template_path": str(template_path),
                "template_sha256": template_id.sha256,
            },
            "conditions": {"context_size": 4096},
            "generation": {"temperature": 0, "max_tokens": 32},
            "execution": {"idle_wait_seconds": 3.0},
            "endpoint": {
                "url": f"http://127.0.0.1:{port}",
                "server_pid": proc.pid,
                "process_start_ticks": start_ticks,
            },
        }
        binding = bind_service(config)
        binding_path = tmp_path / "binding.json"
        binding_path.write_bytes(json_bytes(binding))
        binding_id = hash_file(binding_path)
        config["endpoint"]["binding_path"] = str(binding_path)
        config["endpoint"]["binding_sha256"] = binding_id.sha256

        verified_service = verify_bound_service(config)
        assert verified_service["pid"] == proc.pid

        async def _discover_and_wait() -> tuple[dict, bool]:
            adapter = LocalEngineAdapter(f"http://127.0.0.1:{port}")
            try:
                obs = await adapter.discover(config)
                ready = await adapter.wait_ready(seconds=1.0)
                return obs, ready
            finally:
                await adapter.close()

        obs, ready = asyncio.run(_discover_and_wait())
        assert obs["family"] == "omlx"
        assert obs["endpoints"]["/v1/models/status"]["available"] is True
        assert obs["endpoints"]["/health"]["available"] is True
        assert ready is True
    finally:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait(timeout=5)


def test_omlx_setproctitle_startup_and_adopt_and_endpoint_closed_loop(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Darwin")
    model_dir = _write_minimal_model_dir(tmp_path / "Qwen3-4B-MLX")
    other_dir = _write_minimal_model_dir(tmp_path / "Other-Model")
    shim = write_executable(tmp_path / "app" / "omlx-cli", b"#!/bin/sh\nexit 0\n")
    work_dir = shim.parent.resolve()
    py_exe = Path(sys.executable).resolve()

    declaration = {
        "family": "omlx",
        "executable": str(shim),
        "working_directory": str(work_dir),
        "environment": {},
    }
    config = {
        "engine": {
            "adapter": "local_openai_v1",
            "family": "omlx",
            "served_model": model_dir.name,
            "working_directory": str(work_dir),
            "startup_args": ["serve", "--model-dir", str(model_dir.resolve()), "--headless"],
        },
        "model": {"local_path": str(model_dir.resolve())},
        "conditions": {"context_size": 4096},
        "generation": {"temperature": 0, "max_tokens": 32},
        "execution": {"idle_wait_seconds": 0.2},
    }

    # 1. setproctitle("omlx-server") (single-item or Darwin trailing empty slots) is accepted.
    darwin_rewritten = ["omlx-server", *([""] * 15)]
    validate_startup(config, declaration, ["omlx-server"], py_exe, work_dir)
    validate_startup(config, declaration, darwin_rewritten, py_exe, work_dir)
    # Non-empty trailing arguments after omlx-server are still rejected.
    with pytest.raises(PreflightError, match="local_engine_startup_mismatch"):
        validate_startup(config, declaration, ["omlx-server", "--unexpected"], py_exe, work_dir)
    # Normalization also accepts exec'd `-m omlx.cli serve` against declared `serve`.
    validate_startup(
        config,
        declaration,
        [str(py_exe), "-m", "omlx.cli", "serve", "--model-dir", str(model_dir.resolve()), "--headless"],
        py_exe,
        work_dir,
    )
    # Wrong executable or wrong cwd is still rejected even for rewritten argv.
    with pytest.raises(PreflightError, match="local_engine_executable_mismatch"):
        validate_startup(config, declaration, darwin_rewritten, Path("/bin/sh"), work_dir)
    with pytest.raises(PreflightError, match="local_engine_startup_mismatch"):
        validate_startup(config, declaration, darwin_rewritten, py_exe, tmp_path.resolve())

    # 2. Adopting a running oMLX service with overwritten setproctitle (with Darwin empty slots) must be rejected.
    inst_path = write_installation(tmp_path / "engines" / "omlx", "omlx", shim)
    monkeypatch.setattr(
        candidate,
        "_observe_managed_process",
        lambda _pid, _sys: (darwin_rewritten, py_exe, work_dir),
    )
    with pytest.raises(PreparationError, match="local_engine_startup_mismatch"):
        candidate.create(
            candidate_request(
                installation=inst_path,
                model_path=model_dir,
                out=tmp_path / "cand-adopt-title",
                output_root=tmp_path / "results",
                bundle_path=Path("zh-smoke"),
                server_pid=9999,
            )
        )

    # 3. Online discover rejects mismatched /health pid or mismatched /v1/models/status model_path.
    health_payload = {"status": "healthy", "pid": 999}
    models_status_payload = {"models": [{"id": model_dir.name, "model_path": str(model_dir.resolve())}]}
    status_payload = {"status": "ok", "version": "0.2.15", "active_requests": 0, "waiting_requests": 0, "models_loading": 0}
    binding = {"pid": 123, "start_ticks": 456, "workers": []}

    def handler(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/v1/models":
            return httpx.Response(200, json={"data": [{"id": model_dir.name}]})
        if request.url.path == "/health":
            return httpx.Response(200, json=health_payload)
        if request.url.path == "/api/status":
            return httpx.Response(200, json=status_payload)
        if request.url.path == "/v1/models/status":
            return httpx.Response(200, json=models_status_payload)
        return httpx.Response(404)

    async def _try_discover() -> None:
        adapter = LocalEngineAdapter(
            "http://127.0.0.1:8765",
            transport=httpx.MockTransport(handler),
            binding_verifier=lambda _c: deepcopy(binding),
            start_ticks=lambda _p: 456,
        )
        try:
            await adapter.discover(config)
        finally:
            await adapter.close()

    with pytest.raises(PreflightError, match="omlx_service_unverified"):
        asyncio.run(_try_discover())

    health_payload["pid"] = 123
    models_status_payload["models"][0]["model_path"] = str(other_dir.resolve())
    with pytest.raises(PreflightError, match="served_model_unverified"):
        asyncio.run(_try_discover())

    # Protocol helpers also enforce exact pid and resolved path.
    omlx_models_status(
        json.dumps({"models": [{"id": model_dir.name, "model_path": str(model_dir)}]}),
        model_dir.name,
        str(model_dir.resolve()),
    )
    svc = service("omlx", status_payload, config, health={"status": "healthy", "pid": 123}, expected_pid=123)
    assert svc["version"] == "0.2.15"


def test_offline_bound_rejects_tampered_omlx_health_pid_and_model_path(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    model_dir = _write_minimal_model_dir(tmp_path / "Qwen3-4B-MLX")
    other_dir = _write_minimal_model_dir(tmp_path / "Other-Model")
    config = {
        "engine": {"adapter": "local_openai_v1", "family": "omlx", "served_model": model_dir.name},
        "model": {"local_path": str(model_dir.resolve())},
    }
    monkeypatch.setattr("inferyard.evidence.local_engines.validate_frozen_identity", lambda *_a, **_k: None)
    monkeypatch.setattr("inferyard.evidence.local_engines.validate_binding", lambda *_a, **_k: None)

    def _make_reads(health_pid: int, model_path: str) -> SimpleNamespace:
        status_doc = {"status": "ok", "version": "0.2.15", "active_requests": 0, "waiting_requests": 0, "models_loading": 0}
        capability = {
            "definition": "local-engine-observation.v1",
            "family": "omlx",
            "mode": "native",
            "endpoints": {
                "/v1/models": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"data": [{"id": model_dir.name}]})},
                "/health": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"status": "healthy", "pid": health_pid})},
                "/api/status": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps(status_doc)},
                "/v1/models/status": {"available": True, "status_code": 200, "missing_reason": None, "body": json.dumps({"models": [{"id": model_dir.name, "model_path": model_path}]})},
            },
        }
        props = {
            "service": {"engine": "omlx", "version": "0.2.15", "served_model": model_dir.name, "version_source": "/api/status"},
            "observation": capability,
        }
        obs = {
            "identity": {"local_engine": {"binding": {"service": {"pid": 123}}}, "files": []},
            "engine_capabilities": capability,
            "service_properties": props,
        }
        return SimpleNamespace(observation=lambda name: obs[name])

    assert _bound(_make_reads(123, str(model_dir.resolve())), config) == {"pid": 123}
    # Cross-platform offline replay: macOS POSIX paths must verify even under Windows Path semantics.
    monkeypatch.setattr("inferyard.adapters.local_engines.protocol.Path", PureWindowsPath)
    assert _bound(_make_reads(123, str(model_dir.resolve())), config) == {"pid": 123}
    monkeypatch.undo()
    monkeypatch.setattr("inferyard.evidence.local_engines.validate_frozen_identity", lambda *_a, **_k: None)
    monkeypatch.setattr("inferyard.evidence.local_engines.validate_binding", lambda *_a, **_k: None)
    with pytest.raises(Exception, match="omlx_service_unverified"):
        _bound(_make_reads(456, str(model_dir.resolve())), config)
    with pytest.raises(Exception, match="served_model_unverified"):
        _bound(_make_reads(123, str(other_dir.resolve())), config)
    bad_reads = _make_reads(123, str(model_dir.resolve()))
    bad_reads.observation("engine_capabilities")["endpoints"]["/v1/models/status"]["available"] = None
    with pytest.raises(EvidenceError, match="local_engine_queue_source_mismatch"):
        _bound(bad_reads, config)


def test_omlx_l06_preserves_native_prompt_tokens_per_second_for_short_prefills() -> None:
    # Reviewer case 1: 20 tokens / 14ms rounded to 0.01s, native rate 1428.57 must be preserved.
    dec1 = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    dec1._check_ids({
        "usage": {
            "prompt_tokens": 20,
            "completion_tokens": 10,
            "prompt_tokens_details": {"cached_tokens": 0},
            "prompt_eval_duration": 0.01,
            "prompt_tokens_per_second": 1428.57,
            "generation_duration": 0.2,
            "generation_tokens_per_second": 50.0,
        }
    })
    rec1 = capture_timings(dec1.timings, final=True, definition=OMLX_DEFINITION)
    assert rec1["prompt_per_second"] == 1428.57
    assert capture_timings(rec1, final=True, definition=OMLX_DEFINITION) == rec1
    rates1 = engine_rates({"execution_state": "completed", "engine_build_verified": False, "engine_timings": [rec1]})
    assert rates1["L06"]["value"] == 1428.57
    assert rates1["L06"]["reason"] is None
    assert rates1["L06"]["processed_tokens"] == 20

    # Reviewer case 2: 20 tokens / 4ms rounded to 0.0s, native rate 5000.0 must still produce L06.
    dec2 = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    dec2._check_ids({
        "usage": {
            "prompt_tokens": 20,
            "completion_tokens": 10,
            "prompt_tokens_details": {"cached_tokens": 0},
            "prompt_eval_duration": 0.0,
            "prompt_tokens_per_second": 5000.0,
            "generation_duration": 0.2,
            "generation_tokens_per_second": 50.0,
        }
    })
    rec2 = capture_timings(dec2.timings, final=True, definition=OMLX_DEFINITION)
    assert rec2["prompt_ms"] == 0.0 and rec2["prompt_per_second"] == 5000.0
    rates2 = engine_rates({"execution_state": "completed", "engine_build_verified": False, "engine_timings": [rec2]})
    assert rates2["L06"]["value"] == 5000.0
    assert rates2["L06"]["reason"] is None

    # All-cached prompt (prompt_n == 0) still reports no_uncached_prompt_tokens.
    cached_rec = capture_timings(
        {**rec2, "cache_n": 20, "prompt_n": 0}, final=True, definition=OMLX_DEFINITION
    )
    cached_rates = engine_rates(
        {"execution_state": "completed", "engine_build_verified": False, "engine_timings": [cached_rec]}
    )
    assert cached_rates["L06"]["value"] is None
    assert cached_rates["L06"]["reason"] == "no_uncached_prompt_tokens"

    # Zero native prompt_per_second reports nonpositive_engine_duration.
    zero_rec = capture_timings(
        {**rec2, "prompt_per_second": 0.0}, final=True, definition=OMLX_DEFINITION
    )
    zero_rates = engine_rates(
        {"execution_state": "completed", "engine_build_verified": False, "engine_timings": [zero_rec]}
    )
    assert zero_rates["L06"]["value"] is None
    assert zero_rates["L06"]["reason"] == "nonpositive_engine_duration"

    # Absent prompt_per_second falls back to prompt_n / (prompt_ms / 1000).
    fallback_rec = capture_timings(
        {"cache_n": 0, "prompt_n": 20, "prompt_ms": 200.0, "predicted_n": 10, "predicted_ms": 200.0},
        final=True,
        definition=OMLX_DEFINITION,
    )
    fallback_rates = engine_rates(
        {"execution_state": "completed", "engine_build_verified": False, "engine_timings": [fallback_rec]}
    )
    assert fallback_rates["L06"]["value"] == 100.0


def test_engine_fit_rejects_omlx_consistently(tmp_path: Path) -> None:
    assert "omlx" not in DIAGNOSTIC_ENGINES
    assert "omlx" not in [entry["id"] for entry in engine_fit.capabilities()["engines"]]

    model_dir = _write_minimal_model_dir(tmp_path / "Qwen3-4B-MLX")
    req = SimpleNamespace(
        out=tmp_path / "fit-plan",
        fit_prompts=None,
        fit_max_tokens=32,
        fit_repetitions=1,
        fit_timeout=30.0,
        fit_min_memory_mib=512,
        fit_memory_stop_override_reason=None,
        fit_engines=["omlx"],
        model_path=model_dir,
    )
    with pytest.raises(ContractError, match="engine_fit.engines"):
        engine_fit.prepare(req)

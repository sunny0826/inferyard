"""Unit tests for Gate 0 `inferyard worker --stdio`, live events, and the local warm daemon."""

from __future__ import annotations

import argparse
import json
import os
import shutil
import signal
import socket
import subprocess
import sys
import time
import uuid
from copy import deepcopy
from pathlib import Path

import pytest

from inferyard.bundles.registry import bundle_bytes
from inferyard.cli import arguments
from inferyard.cli._daemon_client import compute_source_fingerprint
from inferyard.config.loader import load_config
from inferyard.config.toml_writer import render
from inferyard.contracts.schema_names import SCHEMA_NAMES
from inferyard.contracts.schemas import schemas_for
from inferyard.platforms.identity import hash_file, process_start_ticks
from inferyard.runtime.live_events import EVENT_STDERR_PREFIX, emit_live_event, live_event_sink
from inferyard.runtime.lock import HostLock

FIXTURE_CONFIG = Path(__file__).resolve().parents[1] / "fixtures" / "config" / "valid.toml"

INFERYARD_BIN = Path(sys.executable).parent / (
    "inferyard.exe" if os.name == "nt" else "inferyard"
)

_MOCK_PRISM_SCRIPT = """import json, sys, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
port = int(sys.argv[sys.argv.index("--port") + 1])
model_path = sys.argv[sys.argv.index("--model") + 1]
class H(BaseHTTPRequestHandler):
    def _reply(self, payload):
        raw = json.dumps(payload).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)
    def do_GET(self):
        if self.path == "/slots":
            self._reply([{"id": 0, "is_processing": False, "params": {
                "seed": 42, "temperature": 0.0, "top_k": 40, "top_p": 1.0,
                "min_p": 0.0, "presence_penalty": 0.0, "repeat_penalty": 1.0, "max_tokens": 128
            }}])
        elif self.path == "/props":
            self._reply({
                "build_info": "b10743-adfffbe41",
                "total_slots": 1,
                "model_path": model_path,
                "default_generation_settings": {"n_ctx": 4096},
                "chat_template": "{{ messages[0]['content'] }}",
            })
        else:
            self._reply({"status": "ok"})
    def do_POST(self):
        n = int(self.headers.get("Content-Length", "0"))
        if n:
            _ = self.rfile.read(n)
        if self.path == "/apply-template":
            (Path(model_path).parent / "in_apply_template").write_text("1", encoding="utf-8")
            time.sleep(8.0)
            self._reply({"prompt": "hi"})
        elif self.path == "/tokenize":
            self._reply({"tokens": [1, 2, 3]})
        else:
            self._reply({"choices": [{"index": 0, "message": {"content": "ok"}, "finish_reason": "stop"}], "usage": {"prompt_tokens": 3, "completion_tokens": 1}})
    def log_message(self, *args):
        pass
ThreadingHTTPServer(("127.0.0.1", port), H).serve_forever()
"""


def _wait_for_file(path: Path, timeout: float = 3.0) -> None:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if path.exists():
            return
        time.sleep(0.01)
    raise AssertionError(f"Timed out waiting for {path}")


def _clean_mock_dirty_lock(mock_pid: int, timeout: float = 2.0) -> None:
    deadline = time.monotonic() + timeout
    while True:
        try:
            with HostLock() as lock:
                if lock.state and lock.state.get("server_pid") == mock_pid:
                    lock.clean()
                return
        except Exception:
            if time.monotonic() >= deadline:
                raise
            time.sleep(0.02)


def _spawn_bound_mock_service(work_dir: Path) -> tuple[subprocess.Popen, Path]:
    work_dir.mkdir(parents=True, exist_ok=True)
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    model = work_dir / "model.gguf"
    model.write_bytes(b"synthetic-model-bytes")
    tmpl = work_dir / "template.jinja"
    tmpl.write_text("{{ messages[0]['content'] }}", encoding="utf-8")
    bundle = work_dir / "zh-svg-pelican.json"
    bundle.write_bytes(bundle_bytes("zh-svg-pelican"))
    bundle_ver = json.loads(bundle.read_text(encoding="utf-8"))["version"]
    exe_path = Path(sys.executable).resolve()
    startup_args = [
        "-u",
        "-c",
        _MOCK_PRISM_SCRIPT,
        "--model",
        str(model.resolve()),
        "-ngl",
        "0",
        "-t",
        "4",
        "-tb",
        "4",
        "--reasoning",
        "off",
        "-np",
        "1",
        "--no-cache-prompt",
        "--no-cache-idle-slots",
        "--cache-ram",
        "0",
        "--host",
        "127.0.0.1",
        "--port",
        str(port),
    ]
    proc = subprocess.Popen(
        [str(exe_path), *startup_args],
        cwd=str(work_dir),
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    deadline = time.monotonic() + 5.0
    while time.monotonic() < deadline:
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=0.1):
                break
        except OSError:
            time.sleep(0.02)

    cfg = deepcopy(load_config(FIXTURE_CONFIG).config.to_dict())
    cfg.update(
        bundle={"path": str(bundle.resolve()), "version": bundle_ver},
        model={
            "display_name": "mock-model",
            "repo": "local",
            "revision": "local",
            "local_path": str(model.resolve()),
            "packing": "GGUF",
            "template_path": str(tmpl.resolve()),
            "template_sha256": hash_file(tmpl).sha256,
        },
        engine={
            "adapter": "prism_llama_server_v1",
            "release": "b10743-adfffbe41",
            "backend": "cpu",
            "binary_path": str(exe_path),
            "binary_sha256": hash_file(exe_path).sha256,
            "startup_args": startup_args,
        },
        endpoint={
            "url": f"http://127.0.0.1:{port}",
            "server_pid": proc.pid,
            "process_start_ticks": process_start_ticks(proc.pid),
            "api_key_env": "INFERYARD_TEST_SECRET",
        },
        conditions={
            "context_size": 4096,
            "threads": 4,
            "threads_batch": 4,
            "slots": 1,
            "cache_policy": "disabled",
            "ac_online": True,
            "profile": "unknown",
            "governor": "unknown",
            "epp": "unknown",
            "allow_unknown_environment": True,
            "model_loaded": True,
            "background_load": "test",
        },
    )
    cfg["generation"].update(temperature=0.0, top_p=1.0, top_k=40, presence_penalty=0.0, max_tokens=128, seed_support="supported")
    cfg["output"].update(
        root=str((work_dir / "runs").resolve()),
        min_available_memory_bytes=1024**3,
    )
    cfg_path = work_dir / "config.toml"
    cfg_path.write_text(render(cfg), encoding="utf-8")
    return proc, cfg_path


def test_schema_names_and_command_module_map_stay_in_sync() -> None:
    assert SCHEMA_NAMES == tuple(sorted(schemas_for()))
    full = arguments.parser()
    subparsers = next(a for a in full._actions if isinstance(a, argparse._SubParsersAction))
    assert set(arguments._COMMAND_MODULE_MAP) == set(subparsers.choices)


def test_daemon_client_imports_only_lightweight_stdlib() -> None:
    code = (
        "import json, sys; import inferyard.cli._daemon_client; "
        "heavy = [m for m in ('argparse', 'asyncio', 'httpx', 'psutil', 'jsonschema') if m in sys.modules]; "
        "print(json.dumps(heavy))"
    )
    proc = subprocess.run([sys.executable, "-c", code], capture_output=True, text=True, check=True)
    assert json.loads(proc.stdout) == []


def test_live_events_default_silent_stderr_mode_and_worker_sink(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.delenv("INFERYARD_STDERR_EVENTS", raising=False)
    emit_live_event({"kind": "run_created", "run_id": "r1", "run_path": "/tmp/r1"})
    captured = capsys.readouterr()
    assert captured.out == "" and captured.err == ""

    monkeypatch.setenv("INFERYARD_STDERR_EVENTS", "1")
    emit_live_event({"kind": "batch_trial_sealed", "trial_id": "t1", "completed": 1})
    captured = capsys.readouterr()
    assert captured.out == "" and captured.err.startswith(EVENT_STDERR_PREFIX)
    assert json.loads(captured.err.removeprefix(EVENT_STDERR_PREFIX).strip()) == {
        "kind": "batch_trial_sealed",
        "trial_id": "t1",
        "completed": 1,
    }

    collected: list[dict] = []
    with live_event_sink(collected.append, worker_mode=True):
        emit_live_event({"kind": "run_created", "run_id": "r2", "run_path": "/tmp/r2"})
    assert capsys.readouterr().err == ""
    assert collected == [{"kind": "run_created", "run_id": "r2", "run_path": "/tmp/r2"}]


def test_source_fingerprint_invalidates_on_edit_revert_add_and_delete(tmp_path: Path) -> None:
    pkg = tmp_path / "pkg"
    (pkg / "sub").mkdir(parents=True)
    a, b = pkg / "a.py", pkg / "sub" / "b.py"
    a.write_text("x = 1\n", encoding="utf-8")
    b.write_text("y = 2\n", encoding="utf-8")
    os.utime(a, ns=(1_700_000_000_000_000_000, 1_700_000_000_000_000_000))
    os.utime(b, ns=(1_800_000_000_000_000_000, 1_800_000_000_000_000_000))
    fp0 = compute_source_fingerprint(str(pkg))

    a.write_text("x = 99\n", encoding="utf-8")
    os.utime(a, ns=(1_750_000_000_000_000_000, 1_750_000_000_000_000_000))
    fp1 = compute_source_fingerprint(str(pkg))
    assert fp1 != fp0

    c = pkg / "sub" / "c.py"
    c.write_text("z = 3\n", encoding="utf-8")
    fp2 = compute_source_fingerprint(str(pkg))
    assert fp2 not in (fp0, fp1)

    c.unlink()
    a.write_text("x = 1\n", encoding="utf-8")
    os.utime(a, ns=(1_700_000_000_000_000_000, 1_700_000_000_000_000_000))
    assert compute_source_fingerprint(str(pkg)) == fp0


@pytest.mark.skipif(os.name == "nt", reason="POSIX worker stdio & AF_UNIX daemon tests")
def test_worker_stdio_exec_env_cwd_live_events_cancel_and_reuse(tmp_path: Path) -> None:
    worker = subprocess.Popen(
        [str(INFERYARD_BIN), "worker", "--stdio"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
        bufsize=1,
    )
    assert worker.stdin is not None and worker.stdout is not None
    srv, cfg_path = _spawn_bound_mock_service(tmp_path / "svc")
    try:
        hello = json.loads(worker.stdout.readline())
        assert hello == {"inferyard_worker": 1, "pid": worker.pid}

        # 1. Custom cwd resolution
        sub_cwd = tmp_path / "work_a"
        sub_cwd.mkdir()
        worker.stdin.write(
            json.dumps(
                {
                    "id": 1,
                    "op": "exec",
                    "argv": ["init", "--out", "rel_ws", "--bundle", "zh-svg-pelican"],
                    "cwd": str(sub_cwd),
                }
            )
            + "\n"
        )
        worker.stdin.flush()
        while (f1 := json.loads(worker.stdout.readline()))["type"] != "done":
            pass
        assert f1["exit_code"] == 0 and (sub_cwd / "rel_ws" / "preparation.json").is_file()

        # 2. Custom env (`INFERYARD_TEST_SECRET`) + stream_events + mid-flight cancel -> 130
        worker.stdin.write(
            json.dumps(
                {
                    "id": 2,
                    "op": "exec",
                    "argv": ["run", "--config", str(cfg_path), "--diagnostic"],
                    "cwd": str(tmp_path),
                    "env": {**os.environ, "INFERYARD_TEST_SECRET": "worker-secret-xyz987"},
                    "stream_events": True,
                }
            )
            + "\n"
        )
        worker.stdin.flush()
        seen_kinds: list[str] = []
        sent_cancel = False
        while True:
            frame = json.loads(worker.stdout.readline())
            assert frame["id"] == 2
            if frame["type"] == "event":
                ev = frame["event"]
                seen_kinds.append(ev["kind"])
                if ev["kind"] == "run_created" and not sent_cancel:
                    sent_cancel = True
                    _wait_for_file(tmp_path / "svc" / "in_apply_template")
                    worker.stdin.write(json.dumps({"id": 2, "op": "cancel"}) + "\n")
                    worker.stdin.flush()
            elif frame["type"] == "done":
                done2 = frame
                break
        assert "run_created" in seen_kinds and "trial_event" in seen_kinds
        assert done2["exit_code"] == 130

        # 3. Baseline env restored (missing INFERYARD_TEST_SECRET blocks with exit_code=2) & worker reusable
        clean_env = dict(os.environ)
        clean_env.pop("INFERYARD_TEST_SECRET", None)
        worker.stdin.write(
            json.dumps(
                {
                    "id": 3,
                    "op": "exec",
                    "argv": ["run", "--config", str(cfg_path), "--diagnostic"],
                    "env": clean_env,
                }
            )
            + "\n"
        )
        worker.stdin.flush()
        while (done3 := json.loads(worker.stdout.readline()))["type"] != "done":
            pass
        assert done3["id"] == 3 and done3["exit_code"] == 2
        assert "credential_reference_unavailable" in json.loads(done3["stdout"])["limitations"]

        worker.stdin.close()
        assert worker.wait(timeout=5) == 0
    finally:
        srv.terminate()
        srv.wait(timeout=5)
        if worker.poll() is None:
            worker.kill()
            worker.wait(timeout=3)
        _clean_mock_dirty_lock(srv.pid)


@pytest.mark.skipif(os.name == "nt", reason="AF_UNIX local warm daemon test")
def test_local_warm_daemon_hit_cwd_env_and_sigint_cancel(tmp_path: Path) -> None:
    short_dir = Path(f"/tmp/iy-test-{os.getuid()}-{uuid.uuid4().hex[:8]}")
    short_dir.mkdir(mode=0o700, exist_ok=True)
    env = {
        **os.environ,
        "INFERYARD_USE_DAEMON": "1",
        "INFERYARD_DAEMON_DIR": str(short_dir),
        "INFERYARD_DAEMON_IDLE_SECONDS": "15",
    }
    env.pop("INFERYARD_NO_DAEMON", None)
    srv, cfg_path = _spawn_bound_mock_service(tmp_path / "d_svc")
    marker = tmp_path / "d_svc" / "in_apply_template"
    run_env = {
        **env,
        "INFERYARD_TEST_SECRET": "daemon-secret-xyz",
        "INFERYARD_STDERR_EVENTS": "1",
    }
    try:
        # 1. First call spawns background warm daemon and succeeds via seamless fallback
        r1 = subprocess.run(
            [str(INFERYARD_BIN), "init", "--out", str(tmp_path / "ws1"), "--bundle", "zh-svg-pelican"],
            env=env,
            capture_output=True,
            text=True,
            check=True,
        )
        assert json.loads(r1.stdout)["status"] == "prepared"

        deadline = time.monotonic() + 5.0
        while time.monotonic() < deadline:
            if list((short_dir / f"inferyard-d-{os.getuid()}").glob("w-*.sock")):
                break
            time.sleep(0.05)
        else:
            pytest.fail("background warm daemon did not bind socket")

        # 2. Second call hits warm daemon with caller cwd & env + SIGINT -> 130
        sub_cwd = tmp_path / "caller_cwd"
        sub_cwd.mkdir()
        r2 = subprocess.run(
            [str(INFERYARD_BIN), "init", "--out", "rel_out", "--bundle", "zh-svg-pelican"],
            cwd=sub_cwd,
            env=env,
            capture_output=True,
            text=True,
            check=True,
        )
        assert json.loads(r2.stdout)["status"] == "prepared"
        assert (sub_cwd / "rel_out" / "preparation.json").is_file()

        def _start_and_wait_in_flight() -> subprocess.Popen[str]:
            marker.unlink(missing_ok=True)
            proc = subprocess.Popen(
                [str(INFERYARD_BIN), "run", "--config", str(cfg_path), "--diagnostic"],
                env=run_env,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                bufsize=1,
            )
            assert proc.stderr is not None
            while err_line := proc.stderr.readline():
                if err_line.startswith(EVENT_STDERR_PREFIX) and '"run_created"' in err_line:
                    _wait_for_file(marker)
                    return proc
            raise AssertionError("run did not emit run_created")

        thin = _start_and_wait_in_flight()
        thin.send_signal(signal.SIGINT)
        assert thin.wait(timeout=5) == 130
        _clean_mock_dirty_lock(srv.pid, timeout=1.0)

        # 3. SIGTERM -> 143 and abrupt SIGKILL (socket EOF) both release HostLock immediately
        thin_term = _start_and_wait_in_flight()
        thin_term.send_signal(signal.SIGTERM)
        assert thin_term.wait(timeout=5) == 128 + int(signal.SIGTERM)
        _clean_mock_dirty_lock(srv.pid, timeout=1.0)

        thin_kill = _start_and_wait_in_flight()
        thin_kill.kill()
        thin_kill.wait(timeout=5)
        _clean_mock_dirty_lock(srv.pid, timeout=1.0)

        # 4. Closed stdout pipe (BrokenPipeError on done) exits 0 without re-running locally
        time.sleep(0.05)
        r_fd, w_fd = os.pipe()
        os.close(r_fd)
        try:
            epipe_proc = subprocess.run(
                [str(INFERYARD_BIN), "init", "--out", str(tmp_path / "ws_epipe"), "--bundle", "zh-svg-pelican"],
                env=env,
                stdout=w_fd,
                stderr=subprocess.PIPE,
                text=True,
                check=False,
            )
        finally:
            os.close(w_fd)
        assert epipe_proc.returncode == 0, epipe_proc.stderr
        assert (tmp_path / "ws_epipe" / "preparation.json").is_file()
    finally:
        srv.terminate()
        srv.wait(timeout=5)
        for p in short_dir.rglob("*.sock"):
            p.unlink(missing_ok=True)
        time.sleep(0.05)
        shutil.rmtree(short_dir, ignore_errors=True)
        _clean_mock_dirty_lock(srv.pid)

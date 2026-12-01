"""Synthetic formal MLX HTTP checks; no model or MLX installation is used."""

import http.client
import importlib.util
import json
import subprocess
import sys
import threading
import time
from contextlib import contextmanager
from pathlib import Path
from types import SimpleNamespace

import pytest

SCRIPT = Path(__file__).parents[2] / "src/inferyard/data/local_engine/mlx_server.py"
SPEC = importlib.util.spec_from_file_location("synthetic_formal_mlx", SCRIPT)
formal = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(formal)


def response(text="42", finish="stop", count=1):
    return SimpleNamespace(
        text=text, finish_reason=finish, generation_tokens=count, prompt_tokens=7
    )


class SyntheticBackend:
    version = "0.0.0+synthetic"
    synthetic = True

    def __init__(self, produce=None, synchronize=None):
        self.produce = produce or (lambda _prompt, _tokens: iter((response(),)))
        self.sync = synchronize or (lambda: None)
        self.calls = []

    def responses(self, prompt, max_tokens):
        self.calls.append((prompt, max_tokens))
        source = self.produce(prompt, max_tokens)
        yield from source

    def synchronize(self):
        self.sync()


def until(predicate):
    deadline = time.monotonic() + 3
    while not predicate():
        if time.monotonic() >= deadline:
            raise AssertionError("synthetic lifecycle did not reach expected state")
        time.sleep(0.005)


def request(instance, method, path, body=None, headers=None):
    client = http.client.HTTPConnection(*instance.server_address, timeout=3)
    raw = json.dumps(body) if body is not None else None
    supplied = {"Content-Type": "application/json", **(headers or {})}
    try:
        client.request(method, path, body=raw, headers=supplied)
        resp = client.getresponse()
        return resp.status, resp.read()
    finally:
        client.close()


def payload(stream=False):
    body = {
        "model": "synthetic",
        "messages": [{"role": "user", "content": "What is 17 + 25?"}],
        "max_tokens": 8,
        "temperature": 0,
        "stream": stream,
    }
    if stream:
        body["stream_options"] = {"include_usage": True}
    return body


@contextmanager
def server(backend=None, key=None):
    backend = backend or SyntheticBackend()
    backend.max_model_len = getattr(backend, "max_model_len", 512)
    backend.prepare_prompt = getattr(backend, "prepare_prompt", lambda prompt, _tokens: prompt)
    instance = formal.FormalServer(("127.0.0.1", 0), backend, "synthetic", key)
    thread = threading.Thread(target=instance.serve_forever, daemon=True)
    thread.start()
    try:
        yield instance
    finally:
        instance.shutdown()
        instance.server_close()
        thread.join(timeout=2)


def test_nonlocal_server_and_model_rejected(tmp_path):
    backend = SyntheticBackend()
    backend.max_model_len = 512
    with pytest.raises(ValueError, match="loopback_required"):
        formal.FormalServer(("0.0.0.0", 0), backend, "synthetic")
    with pytest.raises(ValueError, match="local_model_directory_required"):
        formal.MLXBackend(tmp_path / "missing", 512)


def test_standalone_entry_works_outside_checkout_without_pythonpath(tmp_path):
    result = subprocess.run(
        [sys.executable, "-I", str(SCRIPT), "--help"],
        cwd=tmp_path,
        capture_output=True,
        text=True,
        timeout=5,
        check=False,
    )
    assert result.returncode == 0, result.stderr
    assert "--max-model-len" in result.stdout


def test_mlx_backend_prefers_cross_thread_stream_for_worker_queue(monkeypatch, tmp_path):
    model_dir = tmp_path / "model"
    model_dir.mkdir()
    events = []
    init_thread = threading.get_ident()

    class FakeStreamContext:
        def __init__(self, stream):
            events.append(("ctx", threading.get_ident(), stream))

        def __enter__(self):
            return self

        def __exit__(self, *_args):
            return False

    def fake_load(*_a, **_kw):
        events.append(("load", threading.get_ident(), events[-1][2]))
        return ("fake-model", fake_tok)

    def fake_stream_generate(_model, _tok, *, stream, **_kw):
        if str(stream).startswith("tls:") and threading.get_ident() != init_thread:
            raise RuntimeError("There is no Stream(gpu, 1) in current thread.")
        events.append(("generate", threading.get_ident(), stream))
        yield response()

    fake_tok = SimpleNamespace(apply_chat_template=lambda *_a, **_kw: [1, 2, 3])
    fake_mx = SimpleNamespace(
        gpu="gpu0",
        new_thread_unsafe_stream=lambda dev: f"unsafe:{dev}",
        new_thread_local_stream=lambda dev: f"tls:{dev}",
        stream=FakeStreamContext,
        synchronize=lambda stream: events.append(("sync", threading.get_ident(), stream)),
    )
    fake_mlx_lm = SimpleNamespace(
        load=fake_load,
        stream_generate=fake_stream_generate,
    )
    fake_sample_utils = SimpleNamespace(make_sampler=lambda **_kw: "greedy")
    monkeypatch.setitem(sys.modules, "mlx", SimpleNamespace(core=fake_mx))
    monkeypatch.setitem(sys.modules, "mlx.core", fake_mx)
    monkeypatch.setitem(sys.modules, "mlx_lm", fake_mlx_lm)
    monkeypatch.setitem(sys.modules, "mlx_lm.sample_utils", fake_sample_utils)
    monkeypatch.setattr(formal.legacy, "version", lambda _pkg: "0.32.2")

    backend = formal.MLXBackend(model_dir, 2048)
    assert backend.stream == "unsafe:gpu0"
    assert events == [
        ("ctx", init_thread, "unsafe:gpu0"),
        ("load", init_thread, "unsafe:gpu0"),
        ("sync", init_thread, "unsafe:gpu0"),
    ]
    queue = formal.GenerationQueue(backend)
    try:
        job = queue.submit("1+1=?", 8, enable_thinking=False)
        assert job.output.get(timeout=3) == ("text", "42")
        assert job.output.get(timeout=3) == ("done", ("stop", 7, 1))
        assert queue.poisoned is False
    finally:
        queue.close()
    gen_op, gen_thread, gen_stream = events[3]
    sync_op, sync_thread, sync_stream = events[4]
    assert (gen_op, sync_op) == ("generate", "sync")
    assert gen_thread == sync_thread != init_thread
    assert gen_stream == sync_stream == "unsafe:gpu0"

    events.clear()
    legacy_mx = SimpleNamespace(
        gpu="gpu0",
        new_thread_local_stream=lambda dev: f"tls:{dev}",
        stream=FakeStreamContext,
        synchronize=lambda stream: events.append(("sync", threading.get_ident(), stream)),
    )
    monkeypatch.setitem(sys.modules, "mlx", SimpleNamespace(core=legacy_mx))
    monkeypatch.setitem(sys.modules, "mlx.core", legacy_mx)
    legacy_backend = formal.MLXBackend(model_dir, 2048)
    assert legacy_backend.stream == "tls:gpu0"
    assert [row[0] for row in events] == ["ctx", "load", "sync"]

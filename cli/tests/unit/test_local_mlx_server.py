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

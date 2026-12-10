"""Synthetic formal MLX HTTP checks; no model or MLX installation is used."""

import http.client
import importlib.util
import json
import subprocess
import sys
import threading
import time
from collections import UserDict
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


class _FakeArray:
    def __init__(self, data, dtype=None):
        self.data = data
        self.dtype = dtype
        self.shape = (len(data), len(data[0])) if data and isinstance(data[0], list) else (len(data),)


def _install_vlm_fakes(monkeypatch, *, vlm_stream_gen, include_vlm=True, offline=False):
    events = []

    class FakeStreamContext:
        def __init__(self, stream):
            self.stream = stream

        def __enter__(self):
            return self

        def __exit__(self, *_args):
            return False

    fake_mx = SimpleNamespace(
        gpu="gpu0",
        int32="int32",
        new_thread_unsafe_stream=lambda dev: f"unsafe:{dev}",
        new_thread_local_stream=lambda dev: f"tls:{dev}",
        stream=FakeStreamContext,
        array=lambda data: _FakeArray(data),
        ones=lambda shape, dtype=None: _FakeArray([[1] * shape[1]] * shape[0], dtype=dtype),
        synchronize=lambda stream: events.append(("sync", stream)),
    )

    def failing_mlx_lm_load(*_a, **_kw):
        raise ValueError("Model type qwen4_moe not supported.")

    monkeypatch.setitem(sys.modules, "mlx", SimpleNamespace(core=fake_mx))
    monkeypatch.setitem(sys.modules, "mlx.core", fake_mx)
    monkeypatch.setitem(
        sys.modules,
        "mlx_lm",
        SimpleNamespace(load=failing_mlx_lm_load, stream_generate=lambda *_a, **_kw: iter(())),
    )
    monkeypatch.setitem(
        sys.modules, "mlx_lm.sample_utils", SimpleNamespace(make_sampler=lambda **_kw: "lm-greedy")
    )
    monkeypatch.setattr(formal.legacy, "version", lambda _pkg: "0.32.2")
    monkeypatch.setenv("HF_HUB_OFFLINE", "1" if offline else "0")

    if not include_vlm:
        for mod in (
            "mlx_vlm",
            "mlx_vlm.generate",
            "mlx_vlm.generate.common",
            "mlx_vlm.sample_utils",
        ):
            monkeypatch.setitem(sys.modules, mod, None)
        return events

    def fake_apply_chat_template(_msgs, **kw):
        events.append(("template", kw))
        return UserDict({"input_ids": [[11, 22, 33]]})

    fake_processor = SimpleNamespace(
        tokenizer=SimpleNamespace(apply_chat_template=fake_apply_chat_template)
    )

    def fake_vlm_load(path, **kw):
        events.append(("vlm_load", path, kw))
        return ("vlm-model", fake_processor)

    def fake_vlm_stream_generate(model, processor, **kw):
        events.append(("vlm_generate", model, processor, kw))
        return vlm_stream_gen(kw)

    monkeypatch.setitem(
        sys.modules,
        "mlx_vlm",
        SimpleNamespace(load=fake_vlm_load, stream_generate=fake_vlm_stream_generate),
    )
    monkeypatch.setitem(sys.modules, "mlx_vlm.generate", SimpleNamespace())
    monkeypatch.setitem(
        sys.modules,
        "mlx_vlm.generate.common",
        SimpleNamespace(generation_stream="vlm-stream"),
    )
    monkeypatch.setitem(
        sys.modules,
        "mlx_vlm.sample_utils",
        SimpleNamespace(make_sampler=lambda **_kw: "vlm-greedy"),
    )
    return events


def test_mlx_backend_falls_back_to_mlx_vlm_for_qwen4_moe(monkeypatch, tmp_path):
    model_dir = tmp_path / "qwen4"
    model_dir.mkdir()
    def one_chunk(_kw):
        yield response("42", finish="stop", count=1)

    events = _install_vlm_fakes(monkeypatch, vlm_stream_gen=one_chunk, offline=True)

    backend = formal.MLXBackend(model_dir, 2048)
    assert backend.version == "0.32.2"
    assert backend.sampler == "vlm-greedy"
    assert events[0] == (
        "vlm_load",
        str(model_dir.resolve()),
        {"lazy": False, "trust_remote_code": False, "local_files_only": True},
    )
    assert events[1] == ("sync", "vlm-stream")

    queue = formal.GenerationQueue(backend)
    try:
        job = queue.submit("1+1=?", 8, enable_thinking=False)
        assert job.output.get(timeout=3) == ("text", "42")
        assert job.output.get(timeout=3) == ("done", ("stop", 7, 1))
        assert queue.poisoned is False
    finally:
        queue.close()

    template_calls = [e[1] for e in events if e[0] == "template"]
    assert template_calls == [
        {"tokenize": True, "add_generation_prompt": True, "enable_thinking": False}
    ]
    gen_call = next(e for e in events if e[0] == "vlm_generate")
    assert gen_call[1] == "vlm-model"
    assert gen_call[3]["prompt"] == ""
    assert gen_call[3]["input_ids"].data == [[11, 22, 33]]
    assert gen_call[3]["mask"].data == [[1, 1, 1]]
    assert gen_call[3]["mask"].dtype == "int32"
    assert gen_call[3]["sampler"] == "vlm-greedy"
    assert events[-1] == ("sync", "vlm-stream")


def test_mlx_vlm_coalesces_duplicate_final_length_chunk(monkeypatch, tmp_path):
    model_dir = tmp_path / "qwen4"
    model_dir.mkdir()
    closed = []

    def vlm_stream(_kw):
        try:
            yield response("hel", finish=None, count=1)
            yield response("lo", finish=None, count=2)
            yield response("!", finish="length", count=2)
        finally:
            closed.append(True)

    _install_vlm_fakes(monkeypatch, vlm_stream_gen=vlm_stream)
    backend = formal.MLXBackend(model_dir, 2048)
    queue = formal.GenerationQueue(backend)
    try:
        job = queue.submit("say hi", 2, enable_thinking=False)
        assert job.output.get(timeout=3) == ("text", "hel")
        assert job.output.get(timeout=3) == ("text", "lo!")
        assert job.output.get(timeout=3) == ("done", ("length", 7, 2))
        assert queue.poisoned is False
    finally:
        queue.close()
    assert closed == [True]


def test_mlx_backend_propagates_original_value_error_when_mlx_vlm_absent(monkeypatch, tmp_path):
    model_dir = tmp_path / "qwen4"
    model_dir.mkdir()
    _install_vlm_fakes(monkeypatch, vlm_stream_gen=lambda _kw: iter(()), include_vlm=False)

    with pytest.raises(ValueError, match="Model type qwen4_moe not supported"):
        formal.MLXBackend(model_dir, 2048)


def test_thinking_splitter_handles_qwen_gemma_chunk_boundaries_and_truncation():
    # Qwen3.6/3.8/4: prompt already ends with <think>\n
    sp = formal._ThinkingSplitter("<think>", "</think>", initial_reasoning=True)
    parts = (
        sp.feed("step 1") + sp.feed("</th") + sp.feed("ink>\n\n42") + sp.flush()
    )
    assert "".join(t for c, t in parts if c == "reasoning") == "step 1"
    assert "".join(t for c, t in parts if c == "content") == "42"

    # Gemma-4: <|channel>thought ... <channel|> split across chunks
    sp_gemma = formal._ThinkingSplitter("<|channel>thought", "<channel|>", initial_reasoning=False)
    parts = (
        sp_gemma.feed("<|channel>")
        + sp_gemma.feed("thought\nplan")
        + sp_gemma.feed("<chan")
        + sp_gemma.feed("nel|>\nanswer")
        + sp_gemma.flush()
    )
    assert "".join(t for c, t in parts if c == "reasoning") == "\nplan"
    assert "".join(t for c, t in parts if c == "content") == "answer"

    # Truncated mid-thinking stays in reasoning channel
    sp_trunc = formal._ThinkingSplitter("<think>", "</think>", initial_reasoning=True)
    parts = sp_trunc.feed("still thinking</thi") + sp_trunc.flush()
    assert "".join(t for c, t in parts if c == "reasoning") == "still thinking</thi"
    assert "".join(t for c, t in parts if c == "content") == ""

    # Thinking off / normal answer not touched even if later mentioning <think>
    sp_plain = formal._ThinkingSplitter("<think>", "</think>", initial_reasoning=False)
    parts = sp_plain.feed("Use <think> tag.") + sp_plain.flush()
    assert "".join(t for c, t in parts if c == "reasoning") == ""
    assert "".join(t for c, t in parts if c == "content") == "Use <think> tag."


def test_formal_server_splits_reasoning_content_for_stream_and_nonstream():
    def produce(_prompt, _tokens):
        yield response("plan ", finish=None, count=1)
        yield response("hard</th", finish=None, count=2)
        yield response("ink>\n\n42", finish="stop", count=3)

    backend = SyntheticBackend(produce=produce)
    backend.thinking_spec = lambda _prompt: ("<think>", "</think>", True)
    with server(backend) as inst:
        status, raw = request(inst, "POST", "/v1/chat/completions", payload(stream=False))
        assert status == 200
        doc = json.loads(raw)
        msg = doc["choices"][0]["message"]
        assert msg["reasoning_content"] == "plan hard"
        assert msg["content"] == "42"

        status, raw = request(inst, "POST", "/v1/chat/completions", payload(stream=True))
        assert status == 200
        reasoning, content = [], []
        for line in raw.decode().splitlines():
            if not line.startswith("data: ") or line == "data: [DONE]":
                continue
            chunk = json.loads(line[6:])
            if chunk["choices"]:
                delta = chunk["choices"][0]["delta"]
                if "reasoning_content" in delta:
                    reasoning.append(delta["reasoning_content"])
                if "content" in delta:
                    content.append(delta["content"])
        assert "".join(reasoning) == "plan hard"
        assert "".join(content) == "42"


def test_thinking_spec_requires_trailing_start_tag_and_ignores_user_mentions():
    def _spec(tags, decoded_tail):
        backend = formal.MLXBackend.__new__(formal.MLXBackend)
        backend._thinking = tags
        backend.tokenizer = SimpleNamespace(decode=lambda _ids, **_kw: decoded_tail)
        return backend.thinking_spec([1, 2, 3])

    assert _spec(("<think>", "</think>"), "<|im_start|>assistant\n<think>\n") == ("<think>", "</think>", True)
    assert _spec(("<think>", "</think>"), "What is <think>?<|im_end|>\n<|im_start|>assistant\n") == ("<think>", "</think>", False)
    assert _spec(("<|channel>thought", "<channel|>"), "<|turn>model\n<|channel>thought\n") == ("<|channel>thought", "<channel|>", True)
    assert _spec(("<|channel>thought", "<channel|>"), "<|turn>model\n<|channel>thought\n<channel|>") == ("<|channel>thought", "<channel|>", False)

    def produce(_prompt, _tokens):
        yield response("A tag.", finish="stop", count=2)

    backend = SyntheticBackend(produce=produce)
    backend._thinking = ("<think>", "</think>")
    backend.tokenizer = SimpleNamespace(decode=lambda _ids, **_kw: "What is <think>?<|im_end|>\n<|im_start|>assistant\n")
    backend.prepare_prompt = lambda _prompt, _tokens, **_kw: [1, 2, 3]
    backend.thinking_spec = lambda prompt: formal.MLXBackend.thinking_spec(backend, prompt)
    with server(backend) as inst:
        status, raw = request(inst, "POST", "/v1/chat/completions", payload(stream=False))
        assert status == 200
        msg = json.loads(raw)["choices"][0]["message"]
        assert msg["content"] == "A tag."
        assert not msg.get("reasoning_content")

        status, raw = request(inst, "POST", "/v1/chat/completions", payload(stream=True))
        assert status == 200
        reasoning, content = [], []
        for line in raw.decode().splitlines():
            if not line.startswith("data: ") or line == "data: [DONE]":
                continue
            delta = json.loads(line[6:])["choices"][0]["delta"] if json.loads(line[6:])["choices"] else {}
            reasoning.append(delta.get("reasoning_content", ""))
            content.append(delta.get("content", ""))
        assert "".join(reasoning) == ""
        assert "".join(content) == "A tag."

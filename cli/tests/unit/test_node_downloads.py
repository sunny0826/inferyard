import io
import json
import os
import subprocess
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from inferyard.node import download_manager
from inferyard.provisioning import engine_prepare

REVISION = "a" * 40
MODEL = {
    "kind": "model",
    "title": "Tiny Model",
    "format": "gguf",
    "source": "huggingface",
    "source_url": f"https://huggingface.co/org/repo/resolve/{REVISION}/tiny.gguf",
}
ENGINE = {
    "kind": "engine",
    "title": "llama.cpp",
    "source": "github",
    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/v1/llama-server",
    "family": "llama-cpp",
    "release_id": "v1",
    "build_id": "build-1",
}


def _invoke_worker(monkeypatch, params: dict, destination: Path) -> list[dict]:
    payload = json.dumps({"params": params, "destination": str(destination)}).encode("utf-8")
    monkeypatch.setattr(download_manager.sys, "stdin", SimpleNamespace(buffer=io.BytesIO(payload)))
    buf = io.StringIO()
    monkeypatch.setattr(download_manager.sys, "stdout", buf)
    download_manager._worker()
    frames = []
    for raw_line in buf.getvalue().split("\n"):
        line = raw_line.rstrip("\r")
        if not line:
            continue
        assert line.startswith(download_manager._WORKER_FRAME_PREFIX), line
        frames.append(json.loads(line.removeprefix(download_manager._WORKER_FRAME_PREFIX)))
    return frames


def test_worker_downloads_model_and_engine_and_frames_progress(tmp_path, monkeypatch):
    def upstream(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/api/models/org/repo/revision/main":
            return httpx.Response(200, json={"sha": REVISION})
        if request.url.path == f"/org/repo/resolve/{REVISION}/tiny.gguf":
            return httpx.Response(200, headers={"Content-Length": "8"}, stream=httpx.ByteStream(b"GGUFtest"))
        if request.url.host == "github.com" and request.url.path.endswith("/llama-server"):
            return httpx.Response(200, headers={"Content-Length": "6"}, stream=httpx.ByteStream(b"engine"))
        return httpx.Response(404)

    with httpx.Client(transport=httpx.MockTransport(upstream)) as client:
        resolve, acquire, prepare = (
            download_manager.resolve_model_url,
            download_manager.acquire,
            engine_prepare.prepare,
        )
        monkeypatch.setattr(download_manager, "resolve_model_url", lambda *a, **kw: resolve(*a, client=client, **kw))
        monkeypatch.setattr(download_manager, "acquire", lambda *a, **kw: acquire(*a, client=client, **kw))
        monkeypatch.setattr(engine_prepare, "prepare", lambda *a, **kw: prepare(*a, client=client, **kw))

        out_m = tmp_path / "models" / "named model"
        out_m.parent.mkdir(parents=True, exist_ok=True)
        model_frames = _invoke_worker(
            monkeypatch,
            {**MODEL, "source_url": MODEL["source_url"].replace(REVISION, "main")},
            out_m,
        )
        assert model_frames[-1] == {"result": {"bytes": 8}}
        assert any(f.get("event") == "transfer.progress" for f in model_frames[:-1])
        assert (out_m / "tiny.gguf").read_bytes() == b"GGUFtest"
        assert json.loads((out_m / "source.json").read_text())["revision"] == REVISION

        out_e = tmp_path / "engines" / "llama-cpp-v1"
        engine_frames = _invoke_worker(monkeypatch, ENGINE, out_e)
        assert engine_frames[-1] == {"result": {"bytes": 6}}
        assert (out_e / "llama-server").read_bytes() == b"engine"
        assert (out_e / "engine-prepare.json").is_file()

        miss_frames = _invoke_worker(
            monkeypatch,
            {**MODEL, "source_url": MODEL["source_url"].replace("tiny.gguf", "missing.gguf")},
            tmp_path / "models" / "missing",
        )
        assert miss_frames[-1]["error"]["code"] == "model_acquire_incomplete"
        assert miss_frames[-1]["error"]["details"] == {
            "failure_stage": "download_open",
            "failure_cause": "not_found",
        }

    def timeout_upstream(_request: httpx.Request) -> httpx.Response:
        raise httpx.ConnectTimeout("connect timed out")

    import inferyard.provisioning.parallel_range as pr_mod

    monkeypatch.setattr(pr_mod._rw, "MAX_CHUNK_RETRIES", 0)
    with httpx.Client(transport=httpx.MockTransport(timeout_upstream)) as timeout_client:
        monkeypatch.setattr(
            download_manager, "acquire", lambda *a, **kw: acquire(*a, client=timeout_client, **kw)
        )
        timeout_frames = _invoke_worker(monkeypatch, MODEL, tmp_path / "models" / "timed-out")
    assert timeout_frames[-1]["error"] == {
        "code": "model_acquire_incomplete",
        "message": "model_acquire_incomplete",
        "details": {"failure_stage": "download_open", "failure_cause": "network_timeout"},
    }


def test_worker_managed_venv_install_emits_progress_and_writes_installation(tmp_path, monkeypatch):
    def fake_run(argv, **options):
        assert argv[0] == "uv" and options["check"] and options["stdin"] == subprocess.DEVNULL and options["timeout"] > 0
        if argv[1] == "venv":
            venv_dir = Path(argv[-1])
            py = venv_dir / ("Scripts/python.exe" if os.name == "nt" else "bin/python3")
            py.parent.mkdir(parents=True, exist_ok=True)
            py.write_text("#!/bin/sh\nexit 0\n", encoding="utf-8")
            if os.name != "nt":
                py.chmod(0o755)
        elif argv[1] == "pip":
            assert argv[-1] == "mlx-lm==1.0"
            py = Path(argv[argv.index("--python") + 1])
            dist = py.parent.parent / "lib" / "python3.12" / "site-packages" / "mlx_lm-1.0.dist-info"
            dist.mkdir(parents=True, exist_ok=True)
            (dist / "METADATA").write_text("Metadata-Version: 2.1\nName: mlx-lm\nVersion: 1.0\n", encoding="utf-8")

    monkeypatch.setattr("inferyard.node.engine_venv.find_uv", lambda: "uv")
    monkeypatch.setattr("inferyard.node.engine_venv.subprocess.run", fake_run)

    dest = tmp_path / "engines" / "mlx-lm-v1"
    frames = _invoke_worker(
        monkeypatch,
        {"kind": "engine", "title": "MLX", "family": "mlx-lm", "release_id": "v1", "install_mode": "managed_venv", "packages": ["mlx-lm==1.0"]},
        dest,
    )
    assert frames[-1] == {"result": {"bytes": None}}
    assert any(f.get("event") == "transfer.progress" for f in frames[:-1])
    assert (dest / "installation.json").is_file()


@pytest.mark.parametrize(
    ("url", "browser_url", "kind", "pinned"),
    [
        ("https://huggingface.co/org/repo", "https://huggingface.co/org/repo/tree/main", "directory", False),
        ("https://modelscope.cn/models/org/repo", "https://modelscope.cn/org/repo/tree/master", "directory", False),
        (f"https://modelscope.cn/api/v1/models/org/repo/repo?Revision={REVISION}&FilePath=sub%2Fmodel.gguf", f"https://modelscope.cn/org/repo/blob/{REVISION}/sub/model.gguf", "gguf", True),
    ],
)
def test_model_worker_resolves_repositories_and_accepts_pinned_direct_links(
    tmp_path, monkeypatch, url, browser_url, kind, pinned
):
    proxy, calls = "http://proxy.example:8080", []
    monkeypatch.setattr(download_manager, "resolve_model_url", lambda u, **o: (calls.append((u, o)) or {"pinned_url": u.replace("main", REVISION).replace("master", REVISION)}))
    monkeypatch.setattr(download_manager, "acquire", lambda u, out, **o: (calls.append((u, out, o)) or {"bytes": 8}))
    assert download_manager._download_model(url, tmp_path / "out", {"resume": True, "proxy_origin": proxy}) == {"bytes": 8}
    expected = ([] if pinned else [(browser_url, {"kind": kind, "proxy_origin": proxy})]) + [
        (browser_url.replace("main", REVISION).replace("master", REVISION), tmp_path / "out", {"kind": kind, "progress_stream": True, "resume": True, "proxy_origin": proxy})
    ]
    assert calls == expected


def test_model_worker_enforces_expected_sha256(tmp_path, monkeypatch):
    out_dir = tmp_path / "models" / "tiny"
    out_dir.mkdir(parents=True)
    monkeypatch.setattr(download_manager, "_download_model", lambda _u, _d, _p: {"bytes": 42, "sha256": "a" * 64})

    assert _invoke_worker(monkeypatch, {**MODEL, "expected_sha256": "b" * 64}, out_dir)[-1] == {
        "error": {"code": "checksum_mismatch", "message": "checksum_mismatch"}
    }
    assert _invoke_worker(monkeypatch, {**MODEL, "expected_sha256": "A" * 64}, out_dir)[-1] == {
        "result": {"bytes": 42}
    }

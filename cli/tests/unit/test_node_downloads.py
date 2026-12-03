import asyncio
import json
import os
from pathlib import Path

import pytest

from inferyard.node import download_manager
from inferyard.node.agent import NodeAgent
from inferyard.node.rpc import NodeRPC, RPCError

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

# The worker still runs the real resolver, provisioners and file publication.
# Only the outbound HTTP transport is replaced, inside the child process.
HTTP_WORKER = """
import httpx
from inferyard.node import download_manager as downloads
from inferyard.provisioning import engine_prepare

def upstream(request):
    if request.url.path == "/api/models/org/repo/revision/main":
        return httpx.Response(200, json={"sha": "a" * 40})
    if request.url.path == "/org/repo/resolve/" + "a" * 40 + "/tiny.gguf":
        return httpx.Response(
            200, headers={"Content-Length": "8"}, stream=httpx.ByteStream(b"GGUFtest")
        )
    if request.url.host == "github.com" and request.url.path.endswith("/llama-server"):
        return httpx.Response(
            200, headers={"Content-Length": "6"}, stream=httpx.ByteStream(b"engine")
        )
    return httpx.Response(404)

with httpx.Client(transport=httpx.MockTransport(upstream)) as client:
    resolve = downloads.resolve_model_url
    acquire = downloads.acquire
    prepare = engine_prepare.prepare
    downloads.resolve_model_url = lambda *args, **kw: resolve(*args, client=client, **kw)
    downloads.acquire = lambda *args, **kw: acquire(*args, client=client, **kw)
    engine_prepare.prepare = lambda *args, **kw: prepare(*args, client=client, **kw)
    downloads._worker()
"""

BLOCKING_WORKER = """
import json
import sys
import time
from pathlib import Path

request = json.load(sys.stdin)
out = Path(request["destination"])
out.mkdir(parents=True, exist_ok=True)
(out / "tiny.gguf.part").write_bytes(b"GGUF")
print(json.dumps({
    "event": "transfer.progress",
    "stage": "downloading",
    "downloaded_bytes": 4,
    "total_bytes": 8,
    "bytes_per_second": 12.5,
}), flush=True)
time.sleep(60)
"""


@pytest.mark.parametrize("resume", [False, True])
def test_cancelling_stops_blocked_transfer_and_respects_resume(tmp_path, monkeypatch, resume):
    monkeypatch.setattr(download_manager, "_WORKER", BLOCKING_WORKER)

    async def run():
        events = []
        streaming = asyncio.Event()

        async def sink(event, data):
            assert event == "download.updated"
            record = data["download"]
            events.append(record)
            if record["downloaded_bytes"] == 4:
                streaming.set()

        manager = download_manager.NodeDownloadManager(tmp_path, tmp_path / "workspace", sink)
        rpc = NodeRPC(tmp_path, None, None, downloads=manager)
        try:
            task = await rpc.call("node.download_start", {**MODEL, "resume": resume})
            assert task["state"] == "queued"
            await asyncio.wait_for(streaming.wait(), timeout=10)
            current = (await rpc.call("node.download_list", {}))["downloads"][0]
            assert current["state"] == "downloading"
            assert current["percent"] == 50.0
            assert current["bytes_per_second"] == 12.5
            with pytest.raises(RPCError) as busy:
                await rpc.call("node.download_start", MODEL)
            assert busy.value.code == "conflict"

            cancelled = await asyncio.wait_for(
                rpc.call("node.download_cancel", {"task_id": task["task_id"]}), timeout=8
            )
            assert cancelled["state"] == "cancelled"
            assert cancelled["finished_at"]
            assert cancelled["bytes_per_second"] == 0
            part = rpc.workspace / "models" / "tiny" / "tiny.gguf.part"
            assert part.exists() is resume
            assert events[-1] == cancelled
            assert task["state"] == "queued"
            assert await rpc.call("node.download_cancel", {"task_id": task["task_id"]}) == cancelled
        finally:
            await manager.close()

    asyncio.run(run())


@pytest.mark.parametrize("resume", [False, True])
def test_cancelling_engine_install_leaves_no_partial_directory(tmp_path, monkeypatch, resume):
    monkeypatch.setattr(download_manager, "_WORKER", BLOCKING_WORKER)

    async def run():
        streaming = asyncio.Event()

        async def sink(_event, data):
            if data["download"]["downloaded_bytes"] == 4:
                streaming.set()

        manager = download_manager.NodeDownloadManager(tmp_path, tmp_path / "workspace", sink)
        rpc = NodeRPC(tmp_path, None, None, downloads=manager)
        try:
            task = await rpc.call("node.download_start", {**ENGINE, "resume": resume})
            await asyncio.wait_for(streaming.wait(), timeout=10)
            cancelled = await rpc.call("node.download_cancel", {"task_id": task["task_id"]})
            assert cancelled["state"] == "cancelled"
            assert list((rpc.workspace / "engines").iterdir()) == []
        finally:
            await manager.close()

    asyncio.run(run())


@pytest.mark.parametrize("existing", ["engine-prepare.json", "llama-server", "old.tar.gz.part"])
def test_resumed_engine_install_refuses_a_directory_beyond_partials(tmp_path, existing):
    rpc = NodeRPC(tmp_path, None, None)
    done = rpc.workspace / "engines" / "llama-cpp-v1"
    done.mkdir(parents=True)
    (done / existing).write_text("x", encoding="utf-8")
    (done / "llama-server.part").write_text("x", encoding="utf-8")
    with pytest.raises(RPCError) as conflict:
        rpc._download_manager().start({**ENGINE, "resume": True})
    assert conflict.value.code == "conflict"
    assert (done / existing).is_file()


def test_resumed_engine_install_accepts_partial_only_directory(tmp_path):
    rpc = NodeRPC(tmp_path, None, None)
    partial = rpc.workspace / "engines" / "llama-cpp-v1"
    partial.mkdir(parents=True)
    (partial / "llama-server.part").write_text("x", encoding="utf-8")

    async def run():
        manager = rpc._download_manager()
        try:
            task = manager.start({**ENGINE, "resume": True})
            assert task["state"] == "queued"
        finally:
            await manager.close()

    asyncio.run(run())


def test_agent_close_stops_download_and_queues_terminal_event(tmp_path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", BLOCKING_WORKER)
    monkeypatch.setattr(
        "inferyard.node.agent.load_config", lambda _: {"hub_addrs": ["localhost:1"]}
    )

    async def run():
        agent = NodeAgent(tmp_path)
        try:
            await agent.rpc.call("node.download_start", MODEL)
            while True:
                frame = await asyncio.wait_for(agent.pending_events.get(), timeout=10)
                if frame["data"]["download"]["downloaded_bytes"] == 4:
                    break
        finally:
            await asyncio.wait_for(agent.close(), timeout=8)
        frame = agent.pending_events.get_nowait()
        assert frame["event"] == "download.updated"
        assert frame["data"]["download"]["state"] == "cancelled"
        assert not (agent.rpc.workspace / "models" / "tiny" / "tiny.gguf.part").exists()

    asyncio.run(run())


def test_agent_downloads_model_and_engine_and_emits_isolated_progress(tmp_path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", HTTP_WORKER)

    async def run():
        events = []
        finished = asyncio.Event()

        async def sink(event, data):
            assert event == "download.updated"
            events.append(data["download"])
            if sum(item["finished_at"] is not None for item in events) == 2:
                finished.set()

        manager = download_manager.NodeDownloadManager(tmp_path, tmp_path / "workspace", sink)
        rpc = NodeRPC(tmp_path, None, None, downloads=manager)
        try:
            queued = await rpc.call("node.download_start", {
                **MODEL,
                "task_id": "model",
                "source_url": MODEL["source_url"].replace(REVISION, "main"),
                "out_name": "named model",
            })
            assert queued["task_id"] == "model"
            await rpc.call("node.download_start", {**ENGINE, "task_id": "engine"})
            await asyncio.wait_for(finished.wait(), timeout=10)
            model, engine = (await rpc.call("node.download_list", {}))["downloads"]
        finally:
            await manager.close()
        for record, size in ((model, 8), (engine, 6)):
            assert record["state"] == "done", record["error"]
            assert record["downloaded_bytes"] == record["total_bytes"] == size
            assert record["percent"] == 100.0
            assert record["error"] is None
            progress = [event for event in events if event["task_id"] == record["task_id"]]
            assert any(item["state"] == "downloading" for item in progress)
            assert any(item["state"] == "preparing" for item in progress)
            assert progress[-1] == record
        out = Path(model["out_path"])
        assert out == rpc.workspace / "models" / "named model"
        assert (out / "tiny.gguf").read_bytes() == b"GGUFtest"
        assert json.loads((out / "source.json").read_text())["revision"] == REVISION
        out = Path(engine["out_path"])
        assert out == rpc.workspace / "engines" / "llama-cpp-v1"
        assert (out / "llama-server").read_bytes() == b"engine"
        assert (out / "engine-prepare.json").is_file()

    asyncio.run(run())


def test_failing_transfer_has_terminal_error_and_can_be_listed(tmp_path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", HTTP_WORKER)

    async def run():
        rpc = NodeRPC(tmp_path, None, None)
        await rpc.call("node.download_start", {
            **MODEL,
            "source_url": MODEL["source_url"].replace("tiny.gguf", "missing.gguf"),
        })
        manager = rpc.downloads
        try:
            async with asyncio.timeout(10):
                while not (task := manager.list()[0])["finished_at"]:
                    await asyncio.sleep(0.01)
        finally:
            await manager.close()
        assert task["state"] == "failed"
        assert task["error"]["code"] == "model_acquire_incomplete"
        assert not (rpc.workspace / "models" / "missing").exists()

    asyncio.run(run())


def test_managed_venv_download_emits_installation_stages(tmp_path, monkeypatch):
    monkeypatch.setattr(download_manager, "_WORKER", """
import subprocess
from inferyard.application import engine_detect
from inferyard.node import download_manager as downloads

downloads.NodeRPC._find_uv = staticmethod(lambda: "uv")
def run(argv, **options):
    assert argv[0] == "uv"
    assert options["check"]
    if argv[1] == "pip":
        assert argv[-1] == "mlx-lm==1.0"
        from pathlib import Path
        py = Path(argv[argv.index("--python") + 1])
        dist = py.parent.parent / "lib" / "python3.12" / "site-packages" / "mlx_lm-1.0.dist-info"
        dist.mkdir(parents=True, exist_ok=True)
        (dist / "METADATA").write_text("Metadata-Version: 2.1\\nName: mlx-lm\\nVersion: 1.0\\n", encoding="utf-8")
subprocess.run = run

def init(request):
    request.out.write_text("installation")
    return 0, None
engine_detect.execute = init
downloads._worker()
""")

    async def run():
        states = []
        finished = asyncio.Event()

        async def sink(event, data):
            record = data["download"]
            states.append(record["state"])
            if record["finished_at"]:
                finished.set()

        manager = download_manager.NodeDownloadManager(tmp_path, tmp_path / "workspace", sink)
        rpc = NodeRPC(tmp_path, None, None, downloads=manager)
        try:
            await rpc.call("node.download_start", {
                "kind": "engine",
                "title": "MLX",
                "family": "mlx-lm",
                "release_id": "v1",
                "install_mode": "managed_venv",
                "packages": ["mlx-lm==1.0"],
            })
            await asyncio.wait_for(finished.wait(), timeout=10)
        finally:
            await manager.close()
        task = manager.list()[0]
        assert task["state"] == "done", task["error"]
        assert states == ["downloading", "preparing", "preparing", "preparing", "done"]
        assert (Path(task["out_path"]) / "installation.json").is_file()

    asyncio.run(run())


@pytest.mark.parametrize(
    ("url", "browser_url", "kind", "pinned"),
    [
        (
            "https://huggingface.co/org/repo",
            "https://huggingface.co/org/repo/tree/main",
            "directory", False,
        ),
        (
            "https://modelscope.cn/models/org/repo",
            "https://modelscope.cn/org/repo/tree/master",
            "directory", False,
        ),
        (
            f"https://modelscope.cn/api/v1/models/org/repo/repo?Revision={REVISION}"
            "&FilePath=sub%2Fmodel.gguf",
            f"https://modelscope.cn/org/repo/blob/{REVISION}/sub/model.gguf",
            "gguf", True,
        ),
    ],
)
def test_model_worker_resolves_repositories_and_accepts_pinned_direct_links(
    tmp_path, monkeypatch, url, browser_url, kind, pinned
):
    proxy = "http://proxy.example:8080"
    calls = []

    def resolve(url, **options):
        calls.append((url, options))
        return {"pinned_url": url.replace("main", REVISION).replace("master", REVISION)}

    def acquire(url, out, **options):
        calls.append((url, out, options))
        return {"bytes": 8}

    monkeypatch.setattr(download_manager, "resolve_model_url", resolve)
    monkeypatch.setattr(download_manager, "acquire", acquire)
    result = download_manager._download_model(url, tmp_path / "out", {
        "resume": True, "proxy_origin": proxy,
    })
    assert result == {"bytes": 8}
    expected = []
    if not pinned:
        expected.append((browser_url, {"kind": kind, "proxy_origin": proxy}))
    expected.append((
        browser_url.replace("main", REVISION).replace("master", REVISION),
        tmp_path / "out",
        {"kind": kind, "progress_stream": True, "resume": True, "proxy_origin": proxy},
    ))
    assert calls == expected


def test_download_rejects_unsafe_paths_and_unknown_cancel(tmp_path):
    async def run():
        rpc = NodeRPC(tmp_path, None, None)
        invalid = [
            {**MODEL, "out_name": "../escape"},
            {**MODEL, "out_name": "nested\\file"},
            {**ENGINE, "release_id": "../escape"},
            {**MODEL, "source_url": "https://example.test/tiny.gguf"},
        ]
        if os.name != "nt":
            outside = tmp_path / "external"
            outside.mkdir()
            (rpc.workspace / "models").symlink_to(outside, target_is_directory=True)
            invalid.append(MODEL)
        for params in invalid:
            with pytest.raises(RPCError) as caught:
                await rpc.call("node.download_start", params)
            assert caught.value.code == "invalid_params"
        with pytest.raises(RPCError) as caught:
            await rpc.call("node.download_cancel", {"task_id": "unknown"})
        assert caught.value.code == "not_found"
        assert await rpc.call("node.download_list", {}) == {"downloads": []}

    asyncio.run(run())


def test_model_worker_enforces_expected_sha256(tmp_path, monkeypatch):
    import io
    from types import SimpleNamespace

    out_dir = tmp_path / "models" / "tiny"
    out_dir.mkdir(parents=True)
    monkeypatch.setattr(
        download_manager,
        "_download_model",
        lambda url, dest, params: {"bytes": 42, "sha256": "a" * 64},
    )

    def run_worker(expected: str) -> dict:
        payload = json.dumps({
            "params": {**MODEL, "expected_sha256": expected},
            "destination": str(out_dir),
        }).encode("utf-8")
        monkeypatch.setattr(download_manager.sys, "stdin", SimpleNamespace(buffer=io.BytesIO(payload)))
        buf = io.StringIO()
        monkeypatch.setattr(download_manager.sys, "stdout", buf)
        download_manager._worker()
        return json.loads(buf.getvalue().strip())

    assert run_worker("b" * 64) == {"error": {"code": "checksum_mismatch", "message": "checksum_mismatch"}}
    assert run_worker("A" * 64) == {"result": {"bytes": 42}}


def test_resume_download_removes_corrupted_output_on_checksum_mismatch(tmp_path, monkeypatch):
    async def run():
        mgr = download_manager.NodeDownloadManager(tmp_path / "state", tmp_path / "workspace")

        async def fake_worker(download, params):
            download.destination.mkdir(parents=True, exist_ok=True)
            (download.destination / "tiny.gguf").write_bytes(b"bad")
            (download.destination / "source.json").write_text("{}")
            return {"error": {"code": "checksum_mismatch", "message": "checksum_mismatch"}}

        monkeypatch.setattr(mgr, "_run_worker", fake_worker)
        started = mgr.start({**MODEL, "resume": True, "expected_sha256": "b" * 64})
        dl = mgr.downloads[started["task_id"]]
        assert dl.runner is not None
        await dl.runner
        assert dl.record["state"] == "failed"
        assert dl.record["error"]["code"] == "checksum_mismatch"
        assert not dl.destination.exists()

    asyncio.run(run())

import asyncio
import json
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.node import download_manager
from inferyard.node.download_manager import NodeDownloadManager
from inferyard.node.rpc import NodeRPC, RPCError
from tests.unit.test_node_engine_upgrade import (
    BINARY_UPGRADE_WORKER,
    _FakeJobs,
    _FakeSupervisor,
    _make_exec,
)


def _idle_rpc(state, *, services=(), downloads=None):
    supervisor = SimpleNamespace(list=lambda: list(services))
    jobs = SimpleNamespace(list=lambda: [], has_active_jobs=lambda: False)
    return NodeRPC(state, supervisor, jobs, downloads=downloads)


def _call(rpc, method, params):
    return asyncio.run(rpc.call(method, params))


def test_workspace_set_moves_downloads_and_keeps_old_assets_reachable(tmp_path):
    state = tmp_path / "state"
    rpc = _idle_rpc(state)
    old = rpc.workspace
    old_model = old / "models" / "qwen" / "qwen.gguf"
    old_model.parent.mkdir(parents=True)
    old_model.write_bytes(b"GGUF")
    old_engine = old / "engines" / "llama-cpp-b1"
    old_engine.mkdir(parents=True)
    (old_engine / "engine-prepare.json").write_text("{}")
    target = tmp_path / "D" / "inferyard"

    roots = _call(rpc, "node.workspace_set", {"path": str(target)})

    assert roots["workspace_root"] == str(target)
    assert roots["primary_root"] == str(target / "models")
    assert roots["extra_roots"] == []
    assert (target / "engines").is_dir() and (target / "models").is_dir()
    assert json.loads((state / "workspace.json").read_text())["path"] == str(target)
    manager = NodeDownloadManager(state, rpc.workspace)
    destination = manager._destination(
        "model", {}, "https://huggingface.co/org/repo/resolve/main/m.gguf"
    )
    assert destination.parent == target / "models"

    reopened = _idle_rpc(state)
    assert reopened.workspace == target
    assert _call(reopened, "node.model_roots_get", {}) == roots
    scanned = _call(reopened, "node.assets_scan", {"include_engine_meta": True})["models"]
    assert [m["deletable"] for m in scanned if m["path"] == str(old_model.resolve())] == [True]
    removed = _call(reopened, "node.asset_delete", {"target": str(old_engine), "kind": "engine"})
    assert removed["deleted"] is True
    assert not old_engine.exists()


def test_workspace_set_updates_live_download_manager(tmp_path):
    state = tmp_path / "state"
    downloads = NodeDownloadManager(state, state / "workspace")
    rpc = _idle_rpc(state, downloads=downloads)
    _call(rpc, "node.workspace_set", {"path": str(tmp_path / "data")})
    assert downloads.workspace == (tmp_path / "data").absolute()


def test_workspace_set_rejects_relative_path_and_busy_node(tmp_path):
    rpc = _idle_rpc(tmp_path / "state")
    with pytest.raises(RPCError) as caught:
        _call(rpc, "node.workspace_set", {"path": "relative/dir"})
    assert caught.value.code == "invalid_params"
    assert not (tmp_path / "state" / "workspace.json").exists()

    busy = _idle_rpc(tmp_path / "state", services=[{"status": "running"}])
    with pytest.raises(RPCError) as caught:
        _call(busy, "node.workspace_set", {"path": str(tmp_path / "data")})
    assert caught.value.code == "run_active"


def test_drive_root_workspace_only_allows_deleting_managed_assets(tmp_path):
    rpc = _idle_rpc(tmp_path / "state")
    drive = tmp_path / "drive"
    _call(rpc, "node.workspace_set", {"path": str(drive)})
    personal = drive / "Documents" / "notes.txt"
    personal.parent.mkdir(parents=True)
    personal.write_text("keep")

    for target in (personal, drive / "models", drive):
        with pytest.raises(RPCError) as caught:
            _call(rpc, "node.asset_delete", {"target": str(target)})
        assert caught.value.code == "invalid_params"
    assert personal.is_file()


def test_binary_upgrade_of_engine_in_previous_workspace_moves_it_to_new_one(
    tmp_path: Path, monkeypatch
):
    monkeypatch.setattr(download_manager, "_WORKER", BINARY_UPGRADE_WORKER)
    state = tmp_path / "state"
    old_dir = state / "workspace" / "engines" / "llama-cpp-b8500"
    _make_exec(old_dir / "llama-server")
    (old_dir / "engine-prepare.json").write_text(
        json.dumps({"family": "llama-cpp", "engine_release": "b8500"}), encoding="utf-8"
    )
    new_ws = tmp_path / "D" / "InferYard"

    async def run():
        done = asyncio.Event()
        events = []

        async def sink(event, data):
            events.append(data["download"])
            if data["download"]["finished_at"] is not None:
                done.set()

        mgr = download_manager.NodeDownloadManager(
            state, state / "workspace", sink, supervisor=_FakeSupervisor(), jobs=_FakeJobs(False)
        )
        rpc = NodeRPC(state, _FakeSupervisor(), _FakeJobs(False), downloads=mgr)
        try:
            await rpc.call("node.workspace_set", {"path": str(new_ws)})
            await rpc.call(
                "node.download_start",
                {
                    "kind": "engine",
                    "title": "llama.cpp b8508",
                    "source": "github",
                    "source_url": "https://github.com/ggml-org/llama.cpp/releases/download/b8508/llama.tar.gz",
                    "family": "llama-cpp",
                    "release_id": "b8508",
                    "upgrade": True,
                    "replace_path": str(old_dir / "llama-server"),
                },
            )
            await asyncio.wait_for(done.wait(), timeout=10)
            assert events[-1]["state"] == "done", events[-1]
            assert (new_ws / "engines" / "llama-cpp-b8508" / "llama-server").is_file()
            assert not old_dir.exists()
        finally:
            await mgr.close()

    asyncio.run(run())


def test_run_artifact_cleanup_never_touches_download_drive(tmp_path):
    state = tmp_path / "state"
    rpc = _idle_rpc(state)
    drive = tmp_path / "drive"
    _call(rpc, "node.workspace_set", {"path": str(drive)})
    user_report = drive / "reports" / "q3.xlsx"
    user_report.parent.mkdir(parents=True)
    user_report.write_text("keep")
    artifact = state / "workspace" / "results" / "run-1"
    artifact.mkdir(parents=True)

    result = _call(rpc, "workspace.clean", {})

    assert user_report.is_file()
    assert str(artifact) in result["removed"]


def test_scan_marks_models_from_previous_download_dirs_deletable(tmp_path):
    state = tmp_path / "state"
    rpc = _idle_rpc(state)
    old_model = rpc.workspace / "models" / "old.gguf"
    old_model.parent.mkdir(parents=True)
    old_model.write_bytes(b"GGUF")
    linked = tmp_path / "linked"
    linked.mkdir()
    (linked / "mine.gguf").write_bytes(b"GGUF")
    _call(rpc, "node.workspace_set", {"path": str(tmp_path / "drive")})
    _call(rpc, "node.model_roots_set", {"action": "add", "path": str(linked)})

    scan = _call(rpc, "node.assets_scan", {"include_engine_meta": True})

    verdicts = {Path(m["path"]).name: m["deletable"] for m in scan["models"]}
    assert verdicts == {"old.gguf": True, "mine.gguf": False}


def test_agent_starts_when_configured_download_drive_is_missing(tmp_path):
    state = tmp_path / "state"
    blocker = tmp_path / "unplugged"
    blocker.write_text("not a directory")
    state.mkdir()
    (state / "workspace.json").write_text(json.dumps({"path": str(blocker / "InferYard")}))

    rpc = _idle_rpc(state)

    assert rpc.workspace == blocker / "InferYard"
    assert _call(rpc, "node.model_roots_get", {})["workspace_root"] == str(blocker / "InferYard")


def test_models_on_drive_unplugged_during_switch_return_when_replugged(tmp_path):
    state = tmp_path / "state"
    rpc = _idle_rpc(state)
    usb, unplugged = tmp_path / "usb", tmp_path / "usb-unplugged"
    _call(rpc, "node.workspace_set", {"path": str(usb)})
    model = usb / "models" / "m.gguf"
    model.write_bytes(b"GGUF")
    usb.rename(unplugged)
    _call(rpc, "node.workspace_set", {"path": str(tmp_path / "E")})
    _call(rpc, "node.workspace_set", {"path": str(tmp_path / "F")})
    assert not _call(rpc, "node.assets_scan", {})["models"]

    unplugged.rename(usb)

    saved = json.loads((state / "workspace.json").read_text())["previous"]
    assert saved.count(str(usb)) == 1
    for live in (rpc, _idle_rpc(state)):
        paths = [m["path"] for m in _call(live, "node.assets_scan", {})["models"]]
        assert paths == [str(model.resolve())]

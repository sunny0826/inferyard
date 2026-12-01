import asyncio
import json
from types import SimpleNamespace

import pytest

from inferyard.node.download_manager import NodeDownloadManager
from inferyard.node.rpc import NodeRPC, RPCError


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
    assert str((old / "models").resolve()) in roots["extra_roots"]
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

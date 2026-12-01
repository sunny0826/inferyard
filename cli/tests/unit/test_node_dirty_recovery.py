"""Node runs confirm a dirty host lock only after the recorded service process is gone."""

from pathlib import Path

import pytest

from inferyard.errors import PreflightError
from inferyard.node import dirty_recovery
from inferyard.runtime import lock
from inferyard.runtime.host_files import publish_state

OLD = {"server_pid": 111, "process_start_ticks": 5}
NEW = {"server_pid": 222, "process_start_ticks": 9}


WORKER = {"server_pid": 333, "process_start_ticks": 7}


def _state(tmp_path: Path, monkeypatch, *, dirty=True, local=False):
    path = tmp_path / "inferyard-host.state.json"
    value = {"schema_version": 1, "dirty": dirty}
    if local:
        worker = {"pid": WORKER["server_pid"], "start_ticks": WORKER["process_start_ticks"]}
        service = {"pid": OLD["server_pid"], "start_ticks": OLD["process_start_ticks"]}
        value["local_service"] = {
            "definition": "local-host-service.v1",
            "scope_sha256": "0" * 64,
            "service": {**service, "workers": [worker]},
        }
    if dirty:
        value.update(
            dirty_token="tok", run_id="r", kind="run", endpoint="http://127.0.0.1:1",
            request_id="q", **OLD,
        )
    publish_state(path, value, overwrite=True)
    monkeypatch.setattr(lock, "STATE_PATH", path)


def _alive(monkeypatch, *live):
    def ticks(pid):
        for proc in live:
            if proc["server_pid"] == pid:
                return proc["process_start_ticks"]
        raise PreflightError("service_process_unavailable")

    monkeypatch.setattr(dirty_recovery, "process_start_ticks", ticks)


def test_confirms_dirty_marker_for_new_process_once_old_is_gone(tmp_path, monkeypatch):
    _state(tmp_path, monkeypatch)
    _alive(monkeypatch, NEW)
    request = dirty_recovery.run_request("cfg", tmp_path, NEW)
    assert (request.recovery_confirm, request.recovery_note) == (
        "tok", dirty_recovery.RECOVERY_NOTE
    )


@pytest.mark.parametrize(
    ("dirty", "endpoint", "live"),
    [
        (False, NEW, (NEW,)),  # clean lock
        (True, NEW, (OLD, NEW)),  # crashed service still alive
        (True, OLD, (OLD,)),  # same process as the dirty run
    ],
)
def test_leaves_dirty_marker_alone_otherwise(tmp_path, monkeypatch, dirty, endpoint, live):
    _state(tmp_path, monkeypatch, dirty=dirty)
    _alive(monkeypatch, *live)
    request = dirty_recovery.run_request("cfg", tmp_path, endpoint)
    assert request.recovery_confirm is None and request.recovery_note is None


def test_missing_state_file_needs_no_recovery(tmp_path, monkeypatch):
    monkeypatch.setattr(lock, "STATE_PATH", tmp_path / "absent.json")
    assert dirty_recovery.recovery_fields(NEW) == {}


def test_leaves_dirty_marker_alone_while_an_old_worker_is_alive(tmp_path, monkeypatch):
    _state(tmp_path, monkeypatch, local=True)
    _alive(monkeypatch, NEW, WORKER)
    assert dirty_recovery.recovery_fields(NEW) == {}
    _alive(monkeypatch, NEW)
    assert dirty_recovery.recovery_fields(NEW)["recovery_confirm"] == "tok"

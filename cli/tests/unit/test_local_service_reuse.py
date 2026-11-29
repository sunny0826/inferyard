"""Unit tests for multi-bundle host lock reuse and dirty recovery guards."""

from __future__ import annotations

from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.errors import PreflightError
from inferyard.runtime import lock as lock_mod
from inferyard.runtime.local_host import admit, require_gone
from inferyard.runtime.service_observation import clean_observed


def test_local_host_admit_reuses_clean_service_and_require_gone_guards_dirty(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    lock_dir = tmp_path / "host-lock"
    lock_dir.mkdir(mode=0o700)
    monkeypatch.setattr(lock_mod, "LOCK_PATH", lock_dir / "inferyard-host.lock")
    monkeypatch.setattr(lock_mod, "STATE_PATH", lock_dir / "inferyard-host.state.json")

    config = {
        "model": {"local_path": "/models/m.gguf"},
        "engine": {"family": "polystrata"},
        "generation": {"temperature": 0},
        "conditions": {"context_size": 8192},
    }
    service = {"pid": 777, "start_ticks": 123456, "workers": []}
    identity = {"local_engine": {"binding": {"service": service}}}

    with lock_mod.HostLock() as first_lock:
        admit(first_lock, config, {"bundle_id": "zh-core"}, identity, lambda pid: 123456)
        first_scope = first_lock.local_service["scope_sha256"]
    with lock_mod.HostLock() as second_lock:
        assert second_lock.local_service is None
        admit(second_lock, config, {"bundle_id": "zh-svg-pelican"}, identity, lambda pid: 123456)
        assert second_lock.local_service["scope_sha256"] != first_scope
        assert second_lock.local_service["service"] == service

    with pytest.raises(PreflightError, match="previous_local_process_still_alive"):
        require_gone(service, lambda pid: 123456)

    lmstudio_cfg = {**config, "engine": {"family": "lmstudio"}}
    lms_identity = {
        "local_engine": {"binding": {"service": {"pid": 888, "start_ticks": 654321, "workers": []}}}
    }
    with lock_mod.HostLock() as lms_lock_1:
        admit(lms_lock_1, lmstudio_cfg, {"bundle_id": "zh-core"}, lms_identity, lambda pid: 654321)
    with lock_mod.HostLock() as lms_lock_2:
        assert lms_lock_2.local_service is None
        with pytest.raises(PreflightError, match="local_scope_requires_new_service_process"):
            admit(
                lms_lock_2,
                lmstudio_cfg,
                {"bundle_id": "zh-svg-pelican"},
                lms_identity,
                lambda pid: 654321,
            )

    # Dirty lock recovery: admit(B) must not overwrite A's persisted local_service before verify_manual_recovery.
    svc_a = {"pid": 901, "start_ticks": 111, "workers": [{"pid": 902, "start_ticks": 222}]}
    svc_b = {"pid": 903, "start_ticks": 333, "workers": []}
    id_a = {"local_engine": {"binding": {"service": svc_a}}}
    id_b = {"local_engine": {"binding": {"service": svc_b}}}
    ep_a = {"url": "http://127.0.0.1:49100", "server_pid": 901, "process_start_ticks": 111}
    ep_b = {"url": "http://127.0.0.1:49101", "server_pid": 903, "process_start_ticks": 333}

    with lock_mod.HostLock() as dirty_setup:
        admit(dirty_setup, config, {"bundle_id": "zh-core"}, id_a, lambda pid: 111)
        dirty_setup.dirty("run-a", ep_a, "req-1")
        token = dirty_setup.state["dirty_token"]

    # Case 1: A's main PID exited, but A's worker (902) is still alive -> recovery rejected & A preserved on disk.
    def _worker_still_alive(pid: int) -> int:
        if pid == 902:
            return 222
        if pid == 903:
            return 333
        raise PreflightError("service_process_unavailable")

    monkeypatch.setattr(lock_mod, "process_start_ticks", _worker_still_alive)
    with lock_mod.HostLock() as failed_rec:
        admit(failed_rec, config, {"bundle_id": "zh-core"}, id_b, _worker_still_alive)
        with pytest.raises(PreflightError, match="previous_local_process_still_alive"):
            failed_rec.verify_manual_recovery(token, "stopped A", ep_b)

    with lock_mod.HostLock() as inspect_after_fail:
        assert inspect_after_fail.state["dirty"] is True
        assert inspect_after_fail.state["local_service"]["service"] == svc_a

    # Case 2: Both A and A's worker exited, B is alive -> native clean_observed persists B.
    def _only_b_alive(pid: int) -> int:
        if pid == 903:
            return 333
        raise PreflightError("service_process_unavailable")

    monkeypatch.setattr(lock_mod, "process_start_ticks", _only_b_alive)
    with lock_mod.HostLock() as ok_rec:
        admit(ok_rec, config, {"bundle_id": "zh-core"}, id_b, _only_b_alive)
        rec = ok_rec.verify_manual_recovery(token, "stopped A and worker", ep_b)
        assert rec["old_process_gone"] is True
        clean_observed(ok_rec, SimpleNamespace(observation_mode="native"), None, recovery=rec)

    with lock_mod.HostLock() as inspect_after_ok:
        assert inspect_after_ok.state["dirty"] is False
        assert inspect_after_ok.state["local_service"]["service"] == svc_b

"""A dirty marker on the same local engine clears from a verified idle queue."""

from types import SimpleNamespace

import pytest

from inferyard.errors import PreflightError
from inferyard.runtime.service_observation import clean_observed


class _Lock:
    def __init__(self, local_service=None):
        self.local_service = local_service
        self.state = {"dirty": True, "dirty_token": "a" * 32, "run_id": "old", "request_id": "k"}

    def write(self, state):
        self.state = state


def _adapter(**overrides):
    values = {
        "observation_mode": "native",
        "local_profile": True,
        "queue_ready": True,
        "native_uncertain": False,
        "last_state": None,
        "capability_evidence": {"family": "llama-cpp"},
    }
    return SimpleNamespace(**{**values, **overrides})


def test_idle_local_queue_clears_dirty_without_restart():
    lock = _Lock(local_service={"definition": "local-host-service.v1"})
    cleared = clean_observed(lock, _adapter(), None)
    assert cleared == {
        "dirty_token": "a" * 32,
        "old_run_id": "old",
        "old_process_gone": False,
        "completion_scope": "native_queue_idle",
    }
    assert lock.state["dirty"] is False
    assert lock.state["completion_scope"] == "native_queue_idle"
    assert lock.state["local_service"] == {"definition": "local-host-service.v1"}


@pytest.mark.parametrize(
    "overrides",
    [
        {"queue_ready": False},
        {"native_uncertain": True},
        {"local_profile": False},
        {"capability_evidence": {"family": "vllm"}},
    ],
)
def test_unverified_native_state_still_requires_recovery(overrides):
    lock = _Lock()
    with pytest.raises(PreflightError, match="native_dirty_requires_bound_recovery"):
        clean_observed(lock, _adapter(**overrides), None)
    assert lock.state["dirty"] is True


def test_in_run_cleanup_keeps_receipt_path():
    lock = _Lock()
    with pytest.raises(PreflightError, match="native_dirty_requires_bound_recovery"):
        clean_observed(lock, _adapter(), None, run_id="new", key="other")
    assert lock.state["dirty"] is True

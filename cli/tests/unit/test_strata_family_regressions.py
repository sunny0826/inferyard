from __future__ import annotations

import os
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.adapters.local_engines.protocol import service
from inferyard.application import service_discovery
from inferyard.contracts.validation import json_bytes
from inferyard.platforms.local_engines import offline
from inferyard.platforms.local_engines.startup import validate_startup
from tests.factories import FakeHTTPClient, FakeHTTPResponse, sha256_hex


def test_strata_health_observation_preserves_configured_family() -> None:
    config = {"engine": {"served_model": "qwen4-compact"}, "conditions": {"context_size": 32768}}
    payload = {"service": "strata", "model": "qwen4-compact", "max_context": 32768, "engine": "0.1.74"}
    observed = service("strata", payload, config, health={"service": "strata", "loaded": True})
    assert observed["engine"] == "strata"
    assert observed["version_source"] == "/v1/status"


def test_shared_health_marker_does_not_infer_polystrata(monkeypatch: pytest.MonkeyPatch) -> None:
    class _DiscoveryClient(FakeHTTPClient):
        def stream(self, _method: str, url: str, *, headers=None):
            if url.endswith("/health"):
                return FakeHTTPResponse({"service": "strata", "loaded": True, "max_context": 32768})
            return FakeHTTPResponse({"data": [{"id": "qwen4-compact"}]})

    monkeypatch.setattr(
        service_discovery,
        "collect_listeners",
        lambda: ([{"pid": 42, "listeners": [("127.0.0.1", 48857)]}], []),
    )
    monkeypatch.setattr(service_discovery.httpx, "Client", lambda **_kwargs: _DiscoveryClient({}))

    exit_code, result = service_discovery.execute(SimpleNamespace(command="service discover"))
    assert exit_code == 0
    endpoint = result.details["services"][0]["endpoints"][0]
    assert endpoint["health"] == "2xx" and endpoint["loaded"] is True
    assert "engine_family" not in endpoint


def test_strata_startup_allows_cwd_outside_installation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    installation, runtime_cwd = tmp_path / "strata-v0.2.26", tmp_path / "runtime"
    python = installation / "terminal/0.1.74/python/bin/python"
    config = {"engine": {"family": "strata", "working_directory": str(runtime_cwd), "startup_args": []}}
    declaration = {"working_directory": str(installation), "executable": str(python)}
    monkeypatch.setattr("inferyard.platforms.local_engines.startup.validate_arguments", lambda _c: None)
    validate_startup(config, declaration, [str(python)], python, runtime_cwd)


def test_strata_frozen_identity_allows_cwd_outside_installation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    installation, runtime_cwd = tmp_path / "strata-v0.2.26", tmp_path / "runtime"
    executable = installation / "terminal/0.1.74/python/bin/python"
    declaration = {
        "family": "strata",
        "environment": {},
        "working_directory": str(installation),
        "executable": str(executable),
    }
    runtime, binding = {"installation": declaration, "roots": []}, {}
    runtime_raw, binding_raw = json_bytes(runtime), json_bytes(binding)
    startup_args = [str(installation / "terminal/0.1.74/serve/server.py")]
    argv_raw = b"\0".join(os.fsencode(arg) for arg in [str(executable), *startup_args]) + b"\0"
    service_binding = {
        "argv_sha256": sha256_hex(argv_raw),
        "cwd_sha256": sha256_hex(os.fsencode(str(runtime_cwd))),
    }
    config = {
        "engine": {
            "family": "strata",
            "environment": {},
            "working_directory": str(runtime_cwd),
            "startup_args": startup_args,
            "installation_path": str(tmp_path / "installation.json"),
            "installation_sha256": sha256_hex(runtime_raw),
            "polystrata_config_path": str(tmp_path / "strata-qwen4.json"),
            "polystrata_config_sha256": sha256_hex(b"config"),
        },
        "model": {
            "kind": "strata",
            "local_path": str(tmp_path / "Qwen4.strata"),
            "template_path": str(tmp_path / "template.jinja"),
            "template_sha256": sha256_hex(b"template"),
        },
        "endpoint": {
            "binding_path": str(tmp_path / "binding.json"),
            "binding_sha256": sha256_hex(binding_raw),
        },
    }
    files = [
        {"path": config["engine"]["installation_path"], "sha256": sha256_hex(runtime_raw), "size": len(runtime_raw)},
        {"path": config["endpoint"]["binding_path"], "sha256": sha256_hex(binding_raw), "size": len(binding_raw)},
        {"path": config["model"]["template_path"], "sha256": sha256_hex(b"template"), "size": 8},
        {"path": config["engine"]["polystrata_config_path"], "sha256": sha256_hex(b"config"), "size": 6},
    ]
    for attr, fn in (
        ("validate_value", lambda *_a: None),
        ("validate_binding", lambda *_a: service_binding),
        ("validate_installation_environment", lambda *_a: None),
        ("validate_arguments", lambda *_a: None),
    ):
        monkeypatch.setattr(offline, attr, fn)

    validated = offline.validate_frozen_identity(config, {"runtime": runtime, "binding": binding}, files=files)
    assert validated == service_binding

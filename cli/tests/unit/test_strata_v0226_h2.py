from __future__ import annotations

import json
from pathlib import Path

from inferyard.adapters.local_engines.protocol import models, service
from inferyard.evidence.local_engines import _bound
from inferyard.platforms.local_engines.detect_polystrata import (
    find_polystrata_engine_binaries,
)
from inferyard.platforms.local_engines.strata_layout import resolve_q4_lite_reference


CANONICAL = "qwen4-35b-a3b-compact"
ALIAS = "benchmark-alias"


def _model_listing() -> str:
    return json.dumps(
        {
            "data": [
                {"id": CANONICAL, "aliases": [ALIAS]},
                {"id": ALIAS, "alias_of": CANONICAL},
            ]
        }
    )


def _config() -> dict:
    return {
        "engine": {"family": "polystrata", "served_model": ALIAS},
        "conditions": {"context_size": 32768},
    }


def _status() -> dict:
    return {
        "service": "strata",
        "loaded": True,
        "model": CANONICAL,
        "max_context": 32768,
        "engine": "0.1.74",
    }


def test_alias_resolves_canonical_identity_for_health_and_version() -> None:
    canonical = models(_model_listing(), ALIAS, family="polystrata")
    assert canonical == CANONICAL
    verified = service(
        "polystrata",
        _status(),
        _config(),
        health={"service": "strata", "loaded": True, "model": CANONICAL},
        canonical_model=canonical,
    )
    assert verified["served_model"] == ALIAS


def test_offline_evidence_reconstructs_aliased_service(monkeypatch) -> None:
    health = {"service": "strata", "loaded": True, "model": CANONICAL}
    capability = {
        "definition": "local-engine-observation.v1",
        "family": "polystrata",
        "mode": "native",
        "endpoints": {
            "/v1/models": {"body": _model_listing()},
            "/v1/status": {"body": json.dumps(_status())},
            "/health": {"body": json.dumps(health)},
        },
    }
    properties = {
        "service": {
            "engine": "polystrata",
            "version": "0.1.74",
            "served_model": ALIAS,
            "max_context": 32768,
            "version_source": "/v1/status",
        },
        "observation": capability,
    }
    binding = {"service": {"pid": 42}}
    observations = {
        "identity": {"local_engine": {"binding": binding}, "files": []},
        "engine_capabilities": capability,
        "service_properties": properties,
    }

    class Reads:
        def observation(self, key):
            return observations[key]

    monkeypatch.setattr(
        "inferyard.evidence.local_engines.validate_frozen_identity", lambda *args, **kwargs: None
    )
    monkeypatch.setattr(
        "inferyard.evidence.local_engines.validate_binding", lambda *args, **kwargs: None
    )
    assert _bound(Reads(), _config()) == {"pid": 42}


def test_component_pin_selects_old_version(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    base = root / "components/shapes/q4_lite"
    old = base / "engine/0.1.73-macos-arm64-metal"
    new = base / "engine/0.1.74-macos-arm64-metal"
    for directory in (old, new):
        directory.mkdir(parents=True)
        (directory / "strata").write_bytes(b"engine")
        (directory / "strata").chmod(0o755)
    (base / ".updates").mkdir()
    (base / ".updates/state.json").write_text(
        json.dumps({"engine": {"pinned": old.name}}), encoding="utf-8"
    )
    assert resolve_q4_lite_reference(
        root, "component:strata-q4-lite", "Darwin", "metal"
    ) == old / "strata"


def test_intermediate_component_symlink_escape_is_rejected(tmp_path: Path) -> None:
    root = tmp_path / "strata"
    outside = tmp_path / "outside"
    engine = outside / "engine/0.1.74-macos-arm64-metal"
    engine.mkdir(parents=True)
    (engine / "strata").write_bytes(b"engine")
    (engine / "strata").chmod(0o755)
    (root / "components/shapes").mkdir(parents=True)
    (root / "components/shapes/q4_lite").symlink_to(outside)
    assert find_polystrata_engine_binaries(root, platform_system="Darwin") == {}

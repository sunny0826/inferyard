from __future__ import annotations

import json
import os
from pathlib import Path

import pytest

from inferyard import cli
from inferyard.errors import PreflightError
from inferyard.platforms.local_engines.detect_polystrata import (
    strata_release_from_dir,
    validate_polystrata_layout,
)
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.runtime_archive import has_strata_terminal_layout
from inferyard.provisioning.strata_terminal import (
    STRATA_PINNED_FEED,
    STRATA_RUNTIME_RECEIPT_DEFINITION,
    _platform_key,
    default_strata_terminal,
    parse_terminal_version,
    prepare_strata,
)
from inferyard.provisioning.strata_terminal_archive import proxy_environment
from tests.factories import write_tar_gz

_MACOS = ("Darwin", "arm64")


def _terminal_archive(path: Path, *, strata_exit: int = 0) -> Path:
    return write_tar_gz(
        path,
        [
            ("exec", "bin/strata", f"#!/bin/sh\nexit {strata_exit}\n"),
            ("exec", "bin/strata.cmd", f"@exit /b {strata_exit}\r\n"),
            ("file", "serve/server.py", "print('serve')\n"),
            ("file", "setup.py", "print('setup')\n"),
            ("file", "VERSION", "0.1.74\n"),
            ("exec", "python/bin/python", "#!/bin/sh\nexit 0\n"),
            ("file", "python/lib/site.py", ""),
        ],
    )


def test_pinned_terminal_catalog_and_version_parsing() -> None:
    url, spec = default_strata_terminal("darwin/arm64")
    assert url == f"{STRATA_PINNED_FEED}/{spec['filename']}"
    assert len(spec["sha256"]) == 64 and spec["bytes"] > 0
    assert default_strata_terminal("linux/arm64") is None
    assert parse_terminal_version("strata-control-0.1.74.1-linux-x86_64.tar.gz") == "0.1.74.1"
    assert parse_terminal_version("Strata-0.2.26-macos-arm64.dmg") is None


def test_prepare_strata_installs_terminal_receipt_and_installation(tmp_path: Path) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.26"
    details = prepare_strata(
        out, terminal=str(archive), release_version="v0.2.26",
        data_dir=tmp_path / "Strata-data", platform_info=_MACOS, engine=False,
    )
    assert details["version"] == "v0.2.26" and details["terminal_version"] == "0.1.74"
    assert details["engine_only"] is True and details["ready_to_run"] is False
    terminal = out / "terminal" / "0.1.74"
    assert (terminal / "bin" / "strata").is_file()
    if os.name != "nt":
        assert os.readlink(out / "terminal" / "current") == "0.1.74"
    installation = json.loads(Path(details["installation_path"]).read_text(encoding="utf-8"))
    assert installation["family"] == "strata"
    assert installation["executable"] == str(terminal / "python" / "bin" / "python")
    assert installation["data_dir"] == str(tmp_path / "Strata-data")
    receipt = json.loads((out / ".inferyard-runtime.json").read_text(encoding="utf-8"))
    assert receipt["definition"] == STRATA_RUNTIME_RECEIPT_DEFINITION
    assert receipt["terminal_version"] == "0.1.74" and len(receipt["archive_sha256"]) == 64
    with pytest.raises(PreflightError) as strict:
        validate_polystrata_layout(terminal, terminal / "python" / "bin" / "python")
    assert str(strict.value) == "local_engine_polystrata_engine_missing"


def test_prepare_strata_blocks_on_feed_signature_failure_and_leaves_no_registration(
    tmp_path: Path,
) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz", strata_exit=3)
    out = tmp_path / "engines" / "strata-v0.2.26"
    with pytest.raises(PreparationError) as exc:
        prepare_strata(out, terminal=str(archive), platform_info=_MACOS, engine=False)
    assert exc.value.reason == "strata_feed_signature_invalid"
    assert exc.value.details["failure_stage"] == "verifying"
    assert not (out / "installation.json").exists() and not (out / ".inferyard-runtime.json").exists()


@pytest.mark.parametrize(
    ("kwargs", "reason"),
    [
        ({"expected_sha256": "0" * 64, "platform_info": _MACOS}, "engine_checksum_mismatch"),
        ({"platform_info": ("Darwin", "x86_64"), "engine": False}, "local_engine_platform_unsupported"),
        ({"terminal": "https://example.invalid/strata-control-0.1.74-macos-arm64.tar.gz", "platform_info": _MACOS, "engine": False}, "invalid_input"),
    ],
)
def test_prepare_strata_rejects_invalid_inputs(tmp_path: Path, kwargs: dict, reason: str) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    call = {"terminal": str(archive), **kwargs}
    with pytest.raises(PreparationError) as exc:
        prepare_strata(tmp_path / "out", **call)
    assert exc.value.reason == reason


def test_prepare_strata_resume_and_upgrade_release_semantics(tmp_path: Path) -> None:
    old = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.26"
    first = prepare_strata(out, terminal=str(old), release_version="v0.2.26", platform_info=_MACOS, engine=False)
    assert first["resumed"] is False
    with pytest.raises(PreparationError) as exists:
        prepare_strata(out, terminal=str(old), platform_info=_MACOS, engine=False)
    assert exists.value.reason == "output_exists"

    again = prepare_strata(out, terminal=str(old), resume=True, platform_info=_MACOS, engine=False)
    assert again["resumed"] is True and again["installation_path"] == first["installation_path"]
    assert again["version"] == "v0.2.26"
    assert json.loads((out / ".inferyard-runtime.json").read_text(encoding="utf-8"))["release_version"] == "v0.2.26"

    new = _terminal_archive(tmp_path / "strata-control-0.1.74.2-macos-arm64.tar.gz")
    upgraded = prepare_strata(out, terminal=str(new), resume=True, platform_info=_MACOS, engine=False)
    assert upgraded["resumed"] is False and upgraded["terminal_version"] == "0.1.74.2"
    assert upgraded["version"] is None
    receipt = json.loads((out / ".inferyard-runtime.json").read_text(encoding="utf-8"))
    assert receipt["release_version"] == "" and receipt["terminal_version"] == "0.1.74.2"


def test_cli_prepare_strata_reports_prepared_and_blocks(
    tmp_path: Path, capsys, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr("inferyard.provisioning.strata_terminal._platform_key", lambda _info=None: "darwin/arm64")
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.26"
    code = cli.main(
        ["engine", "prepare-strata", "--out", str(out), "--terminal", str(archive), "--release-version", "v0.2.26", "--skip-engine"]
    )
    result = json.loads(capsys.readouterr().out)
    assert code == 0 and result["status"] == "prepared" and result["details"]["version"] == "v0.2.26"
    blocked = cli.main(["engine", "prepare-strata", "--out", str(out), "--terminal", str(archive)])
    assert blocked == 2 and json.loads(capsys.readouterr().out)["limitations"] == ["output_exists"]


def test_platform_keys_release_version_and_proxy_helpers(tmp_path: Path) -> None:
    assert _platform_key(("Linux", "x86_64")) == "linux/amd64"
    assert _platform_key(("Windows", "AMD64")) == "windows/amd64"
    assert _platform_key(("Darwin", "arm64")) == "darwin/arm64"
    assert has_strata_terminal_layout({"bin/strata.cmd", "serve/server.py"})
    assert not has_strata_terminal_layout({"bin/strata.cmd"})
    assert strata_release_from_dir(tmp_path / "strata-v0.2.26") == "v0.2.26"
    assert strata_release_from_dir(tmp_path / "strata") is None

    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    details = prepare_strata(tmp_path / "engines" / "strata-v0.2.26", terminal=str(archive), platform_info=_MACOS, engine=False)
    assert details["version"] is None
    assert json.loads(Path(details["installation_path"]).with_name(".inferyard-runtime.json").read_text(encoding="utf-8"))["release_version"] == ""

    env = proxy_environment("http://127.0.0.1:7890")
    assert env == {key: "http://127.0.0.1:7890" for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy")}
    assert proxy_environment(None) == {}

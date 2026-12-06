from __future__ import annotations

import gzip
import io
import json
import os
from pathlib import Path
import tarfile

import pytest

from inferyard import cli
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.provisioning.strata_terminal import (
    STRATA_PINNED_FEED,
    STRATA_RUNTIME_RECEIPT_DEFINITION,
    default_strata_terminal,
    parse_terminal_version,
    prepare_strata,
)

_MACOS = ("Darwin", "arm64")


def _terminal_archive(path: Path, *, strata_exit: int = 0) -> Path:
    entries = [
        ("exec", "bin/strata", f"#!/bin/sh\nexit {strata_exit}\n"),
        ("exec", "bin/strata.cmd", f"@exit /b {strata_exit}\r\n"),
        ("file", "serve/server.py", "print('serve')\n"),
        ("file", "setup.py", "print('setup')\n"),
        ("file", "VERSION", "0.1.74\n"),
        ("exec", "python/bin/python", "#!/bin/sh\nexit 0\n"),
        ("file", "python/lib/site.py", ""),
    ]
    buf = io.BytesIO()
    with gzip.GzipFile(fileobj=buf, mode="wb", mtime=0) as gz:
        with tarfile.open(fileobj=gz, mode="w") as pkg:
            for kind, name, payload in entries:
                data = payload.encode("utf-8")
                info = tarfile.TarInfo(name)
                info.size = len(data)
                info.mode = 0o755 if kind == "exec" else 0o644
                pkg.addfile(info, io.BytesIO(data))
    path.write_bytes(buf.getvalue())
    return path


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
        out,
        terminal=str(archive),
        release_version="v0.2.26",
        data_dir=tmp_path / "Strata-data",
        platform_info=_MACOS,
        engine=False,
    )
    assert details["version"] == "v0.2.26" and details["terminal_version"] == "0.1.74"
    assert details["engine_only"] is True
    assert details["ready_to_run"] is False  # engine=False: no engine component, so it cannot serve yet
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
    # A Terminal without its engine component cannot serve; managed installs add it from the signed feed.
    from inferyard.errors import PreflightError
    from inferyard.platforms.local_engines.detect_polystrata import validate_polystrata_layout

    with pytest.raises(PreflightError) as strict:
        validate_polystrata_layout(terminal, terminal / "python" / "bin" / "python")
    assert str(strict.value) == "local_engine_polystrata_engine_missing"


def test_prepare_strata_blocks_on_feed_signature_failure_and_leaves_no_registration(
    tmp_path: Path,
) -> None:
    archive = _terminal_archive(
        tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz", strata_exit=3
    )
    out = tmp_path / "engines" / "strata-v0.2.26"
    with pytest.raises(PreparationError) as exc:
        prepare_strata(out, terminal=str(archive), platform_info=_MACOS, engine=False)
    assert exc.value.reason == "strata_feed_signature_invalid"
    assert exc.value.details["failure_stage"] == "verifying"
    assert not (out / "installation.json").exists()
    assert not (out / ".inferyard-runtime.json").exists()


def test_prepare_strata_rejects_checksum_and_platform(tmp_path: Path) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    with pytest.raises(PreparationError) as checksum:
        prepare_strata(
            tmp_path / "a",
            terminal=str(archive),
            expected_sha256="0" * 64,
            platform_info=_MACOS,
        )
    assert checksum.value.reason == "engine_checksum_mismatch"
    with pytest.raises(PreparationError) as platform:
        prepare_strata(tmp_path / "b", terminal=str(archive), platform_info=("Darwin", "x86_64"), engine=False)
    assert platform.value.reason == "local_engine_platform_unsupported"


def test_prepare_strata_resume_reuses_matching_terminal(tmp_path: Path) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.26"
    first = prepare_strata(
        out, terminal=str(archive), release_version="v0.2.26", platform_info=_MACOS, engine=False
    )
    assert first["resumed"] is False
    with pytest.raises(PreparationError) as exists:
        prepare_strata(out, terminal=str(archive), platform_info=_MACOS, engine=False)
    assert exists.value.reason == "output_exists"
    again = prepare_strata(out, terminal=str(archive), resume=True, platform_info=_MACOS, engine=False)
    assert again["resumed"] is True
    assert again["installation_path"] == first["installation_path"]
    # A resume that omits --release-version keeps the release the matching receipt recorded.
    assert again["version"] == "v0.2.26"
    receipt = json.loads((out / ".inferyard-runtime.json").read_text(encoding="utf-8"))
    assert receipt["release_version"] == "v0.2.26"


def test_cli_prepare_strata_reports_prepared_and_blocks(
    tmp_path: Path, capsys, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.setattr(
        "inferyard.provisioning.strata_terminal._platform_key",
        lambda _info=None: "darwin/arm64",
    )
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.26"
    code = cli.main(
        [
            "engine",
            "prepare-strata",
            "--out",
            str(out),
            "--terminal",
            str(archive),
            "--release-version",
            "v0.2.26",
            "--skip-engine",
        ]
    )
    result = json.loads(capsys.readouterr().out)
    assert code == 0
    assert result["status"] == "prepared"
    assert result["details"]["version"] == "v0.2.26"
    blocked = cli.main(
        [
            "engine",
            "prepare-strata",
            "--out",
            str(tmp_path / "engines" / "strata-v0.2.26"),
            "--terminal",
            str(archive),
        ]
    )
    assert blocked == 2
    assert json.loads(capsys.readouterr().out)["limitations"] == ["output_exists"]


def test_platform_keys_match_pinned_archives_and_feed_selection() -> None:
    from inferyard.provisioning.runtime_archive import has_strata_terminal_layout
    from inferyard.provisioning.strata_terminal import _platform_key

    assert _platform_key(("Linux", "x86_64")) == "linux/amd64"
    assert _platform_key(("Windows", "AMD64")) == "windows/amd64"
    assert _platform_key(("Darwin", "arm64")) == "darwin/arm64"
    # The official Windows Terminal ships bin/strata.cmd, not strata.exe.
    assert has_strata_terminal_layout({"bin/strata.cmd", "serve/server.py"})
    assert not has_strata_terminal_layout({"bin/strata.cmd"})


def test_custom_remote_terminal_requires_a_trusted_digest(tmp_path: Path) -> None:
    with pytest.raises(PreparationError) as exc:
        prepare_strata(
            tmp_path / "a",
            terminal="https://example.invalid/strata-control-0.1.74-macos-arm64.tar.gz",
            platform_info=_MACOS,
            engine=False,
        )
    assert exc.value.reason == "invalid_input"


def test_detect_reports_release_version_for_versioned_strata_dirs(tmp_path: Path) -> None:
    from inferyard.platforms.local_engines.detect_polystrata import strata_release_from_dir

    assert strata_release_from_dir(tmp_path / "strata-v0.2.26") == "v0.2.26"
    assert strata_release_from_dir(tmp_path / "strata") is None


def test_release_version_stays_unknown_without_a_source(tmp_path: Path) -> None:
    archive = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    details = prepare_strata(
        tmp_path / "engines" / "strata-v0.2.26", terminal=str(archive), platform_info=_MACOS, engine=False
    )
    # The Terminal build number is not the Strata release; Studio falls back to the directory name.
    assert details["version"] is None
    receipt = json.loads(Path(details["installation_path"]).with_name(".inferyard-runtime.json").read_text(encoding="utf-8"))
    assert receipt["release_version"] == ""


def test_terminal_subprocesses_receive_the_explicit_proxy() -> None:
    from inferyard.provisioning.strata_terminal_archive import proxy_environment

    env = proxy_environment("http://127.0.0.1:7890")
    assert env == {key: "http://127.0.0.1:7890" for key in ("HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy")}
    assert proxy_environment(None) == {}


def test_resume_with_a_different_archive_does_not_inherit_the_old_release(tmp_path: Path) -> None:
    old = _terminal_archive(tmp_path / "strata-control-0.1.74-macos-arm64.tar.gz")
    new = _terminal_archive(tmp_path / "strata-control-0.1.74.2-macos-arm64.tar.gz")
    out = tmp_path / "engines" / "strata-v0.2.27"
    prepare_strata(out, terminal=str(old), release_version="v0.2.26", platform_info=_MACOS, engine=False)
    upgraded = prepare_strata(out, terminal=str(new), resume=True, platform_info=_MACOS, engine=False)
    assert upgraded["resumed"] is False and upgraded["terminal_version"] == "0.1.74.2"
    assert upgraded["version"] is None
    receipt = json.loads((out / ".inferyard-runtime.json").read_text(encoding="utf-8"))
    assert receipt["release_version"] == "" and receipt["terminal_version"] == "0.1.74.2"

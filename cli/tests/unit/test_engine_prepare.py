"""Security boundary tests for engine archive unpacking and URL sanitization."""

import stat

import httpx
import pytest

from inferyard.application.preparation import execute_polystrata_prepare
from inferyard.provisioning import engine_prepare, polystrata_archive, polystrata_prepare
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import FakeHTTPClient, FakeHTTPResponse, tar_gz_bytes, write_tar_gz, zip_bytes


def _staging_dirs(parent):
    return [p for p in parent.iterdir() if p.name.startswith(".engine-prepare-")]


@pytest.mark.parametrize(
    ("url", "payload", "expected_reason"),
    [
        ("https://example.test/not-engine.bin", b"x", "engine_binary_missing"),
        ("https://example.test/no-bin.tar.gz", tar_gz_bytes([("file", "README.md", b"hi")]), "engine_binary_missing"),
        ("https://example.test/no-bin.zip", zip_bytes({"README.md": b"hi"}), "engine_binary_missing"),
        ("https://example.test/corrupt.tar.gz", b"not-gzip", "engine_unpack_failed"),
        ("https://example.test/corrupt.zip", b"not-zip", "engine_unpack_failed"),
        ("https://example.test/traversal.tar.gz", tar_gz_bytes([("file", "../evil", b"x")]), "unsafe_archive_entry"),
        ("https://example.test/abs.tar.gz", tar_gz_bytes([("file", "/etc/passwd", b"x")]), "unsafe_archive_entry"),
        ("https://example.test/abs-link.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("symlink", "bad", "/etc/passwd")]), "unsafe_archive_entry"),
        ("https://example.test/escape-link.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("symlink", "sub/bad", "../../outside")]), "unsafe_archive_entry"),
        ("https://example.test/chained-escape.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("symlink", "sub/a", ".."), ("symlink", "sub/b", "a/..")]), "unsafe_archive_entry"),
        ("https://example.test/loop-link.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("symlink", "a", "b"), ("symlink", "b", "a")]), "unsafe_archive_entry"),
        ("https://example.test/write-through-link.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("symlink", "sub", "inner"), ("file", "sub/evil", b"x")]), "unsafe_archive_entry"),
        ("https://example.test/hardlink-escape.tar.gz", tar_gz_bytes([("file", "llama-server", b"bin"), ("hardlink", "bad", "../../etc/passwd")]), "unsafe_archive_entry"),
        ("https://example.test/fifo.tar.gz", tar_gz_bytes([("fifo", "pipe")]), "unsafe_archive_entry"),
        ("https://example.test/traversal.zip", zip_bytes({"../evil": b"x"}), "unsafe_archive_entry"),
        ("https://example.test/symlink.zip", zip_bytes({"bad": {"data": b"/etc/passwd", "attr": (stat.S_IFLNK | 0o777) << 16}}), "unsafe_archive_entry"),
    ],
)
def test_prepare_rejects_invalid_or_unsafe_archives(tmp_path, url, payload, expected_reason):
    out = tmp_path / "out"
    with pytest.raises(PreparationError, match=expected_reason):
        engine_prepare.prepare(url, out, client=FakeHTTPClient({url: FakeHTTPResponse(payload)}))
    assert not out.exists() and _staging_dirs(tmp_path) == []


def test_prepare_rejects_invalid_urls_existing_output_and_http_errors(tmp_path):
    with pytest.raises(PreparationError) as exc_info:
        engine_prepare.prepare("https://example.test/engine.tar.gz?token=SECRET", tmp_path / "out")
    assert exc_info.value.reason == "invalid_engine_source" and "SECRET" not in str(exc_info.value)

    existing = tmp_path / "existing"
    existing.mkdir()
    with pytest.raises(PreparationError, match="output_exists"):
        engine_prepare.prepare("https://example.test/engine.tar.gz", existing)

    url = "https://example.test/engine.tar.gz"
    with pytest.raises(PreparationError, match="engine_acquire_incomplete"):
        engine_prepare.prepare(url, tmp_path / "net-fail", client=FakeHTTPClient({url: httpx.ConnectError("offline")}))
    assert _staging_dirs(tmp_path) == []


def test_polystrata_archive_extract_validates_symlinks_and_entrypoint_imports(tmp_path):
    assert callable(execute_polystrata_prepare) and callable(polystrata_prepare.prepare_polystrata)

    def _extract(tar_path, out_dir):
        polystrata_archive.acquire_runtime_tree(
            out_dir, remote_source=None, local_archive=tar_path, kind="tar_gz",
            expected_sha256=None, resume=False, timeout_seconds=30.0, proxy_origin=None,
            client=None, emitter=polystrata_archive.ProgressEmitter(enabled=False),
        )

    base = [("file", "PolyStrata-v1/terminal/setup.py", b"print('ok')\n"), ("file", "PolyStrata-v1/terminal/serve/server.py", b"print('srv')\n")]
    valid_tar = write_tar_gz(tmp_path / "polystrata-valid.tar.gz", [*base, ("symlink", "PolyStrata-v1/terminal/link.py", "setup.py")])
    out_ok = tmp_path / "ps-ok"
    _extract(valid_tar, out_ok)
    assert (out_ok / "terminal" / "setup.py").is_file() and (out_ok / "terminal" / "link.py").is_symlink()

    unsafe_tar = write_tar_gz(tmp_path / "polystrata-unsafe.tar.gz", [*base, ("symlink", "PolyStrata-v1/terminal/escape", "../../etc/passwd")])
    with pytest.raises(PreparationError, match="unsafe_archive_entry"):
        _extract(unsafe_tar, tmp_path / "ps-bad")

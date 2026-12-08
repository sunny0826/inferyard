"""Unit tests for tools/release_ci.py."""

from __future__ import annotations

import io
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import release_ci  # noqa: E402


class _FakeResp(io.BytesIO):
    def __enter__(self) -> _FakeResp:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()


class ReleaseCITests(unittest.TestCase):
    def _seed_versions(self, root: Path, cli: str, init: str, studio: str) -> None:
        (root / "cli/src/inferyard").mkdir(parents=True, exist_ok=True)
        (root / "studio").mkdir(parents=True, exist_ok=True)
        (root / "cli/pyproject.toml").write_text(
            f'[project]\nname = "inferyard"\nversion = "{cli}"\n', encoding="utf-8"
        )
        (root / "cli/src/inferyard/__init__.py").write_text(
            f'__version__ = "{init}"\n', encoding="utf-8"
        )
        (root / "studio/VERSION").write_text(f"{studio}\n", encoding="utf-8")

    def test_validate_version_tag_push_and_mismatch(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            self._seed_versions(root, "0.0.41", "0.0.41", "0.0.41")
            out = release_ci.validate_version(
                root,
                event_name="push",
                ref="refs/tags/v0.0.41",
                ref_type="tag",
                ref_name="v0.0.41",
            )
            self.assertEqual(
                out,
                {
                    "version": "0.0.41",
                    "tag": "v0.0.41",
                    "allow_release": "true",
                    "is_tag_push": "true",
                },
            )
            self._seed_versions(root, "0.0.41", "0.0.40", "0.0.41")
            with self.assertRaises(SystemExit):
                release_ci.validate_version(
                    root,
                    event_name="push",
                    ref="refs/tags/v0.0.41",
                    ref_type="tag",
                    ref_name="v0.0.41",
                )
            for bad_studio in ("", "v0.0.41", "0.0.41\n0.0.42", "0.0.40"):
                self._seed_versions(root, "0.0.41", "0.0.41", bad_studio)
                with self.subTest(bad_studio=bad_studio), self.assertRaises(SystemExit):
                    release_ci.validate_version(
                        root,
                        event_name="push",
                        ref="refs/tags/v0.0.41",
                        ref_type="tag",
                        ref_name="v0.0.41",
                    )

    def test_select_darwin_runner_api_and_fallback(self) -> None:
        payload = json.dumps(
            {
                "runners": [
                    {
                        "status": "online",
                        "labels": [{"name": "self-hosted"}, {"name": "macOS"}, {"name": "ARM64"}],
                    }
                ]
            }
        ).encode("utf-8")
        out, _ = release_ci.select_darwin_runner(
            token="tok",
            repo="owner/repo",
            self_hosted_var="",
            opener=lambda _req, timeout=10: _FakeResp(payload),
        )
        self.assertEqual(out["is_self_hosted"], "true")
        self.assertEqual(json.loads(out["runner_json"]), ["self-hosted", "macOS", "ARM64"])

        fallback, _ = release_ci.select_darwin_runner(token="", repo="owner/repo", self_hosted_var="")
        self.assertEqual(fallback["is_self_hosted"], "false")
        self.assertEqual(json.loads(fallback["runner_json"]), "macos-15")

    def test_verify_smoke_dmg_and_sha256sums(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = Path(td)
            (root / "versions.json").write_text('{"tool_version": "0.0.41"}', encoding="utf-8")
            (root / "studio_report.schema.json").write_text('{"$id": "urn:test"}', encoding="utf-8")
            release_ci.verify_cli_smoke(root, "0.0.41")

            mnt = root / "dmg"
            mnt.mkdir()
            (mnt / "Applications").mkdir()
            (mnt / "InferYard Studio.app").mkdir()
            (mnt / ".DS_Store").write_text("", encoding="utf-8")
            release_ci.verify_dmg_entries(mnt)

            assets = root / "assets"
            assets.mkdir()
            for idx in range(5):
                (assets / f"asset-{idx}.bin").write_bytes(f"data-{idx}".encode())
            sums = release_ci.generate_sha256sums(assets)
            self.assertEqual(len(sums.read_text(encoding="utf-8").splitlines()), 5)


if __name__ == "__main__":
    unittest.main()

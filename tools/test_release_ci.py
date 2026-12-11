"""Unit tests for tools/release_ci.py."""

from __future__ import annotations

import hashlib
import io
import json
import re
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

    def _seed_release_assets(self, assets: Path, version: str = "0.0.45") -> dict[str, bytes]:
        assets.mkdir(parents=True, exist_ok=True)
        payloads = {
            f"inferyard-{version}-py3-none-any.whl": b"cli-wheel",
            f"inferyard-{version}.tar.gz": b"cli-sdist",
            f"inferyard-studio-v{version}-darwin-arm64.dmg": b"studio-darwin",
            f"inferyard-studio-v{version}-linux-amd64.tar.gz": b"studio-linux",
            f"inferyard-studio-v{version}-windows-amd64.exe": b"studio-windows",
            f"inferyardd-v{version}-darwin-arm64": b"inferyardd-darwin",
            f"inferyardd-v{version}-darwin-amd64": b"inferyardd-darwin-amd64",
            f"inferyardd-v{version}-linux-amd64": b"inferyardd-linux",
            f"inferyardd-v{version}-linux-arm64": b"inferyardd-linux-arm64",
            f"inferyardd-v{version}-windows-amd64.exe": b"inferyardd-windows",
            f"inferyard-v{version}-darwin-arm64": b"inferyard-darwin",
            f"inferyard-v{version}-darwin-amd64": b"inferyard-darwin-amd64",
            f"inferyard-v{version}-linux-amd64": b"inferyard-linux",
            f"inferyard-v{version}-linux-arm64": b"inferyard-linux-arm64",
            f"inferyard-v{version}-windows-amd64.exe": b"inferyard-windows",
        }
        for name, data in payloads.items():
            (assets / name).write_bytes(data)
        return payloads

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
            payloads = self._seed_release_assets(assets, version="0.0.45")
            self.assertEqual(len(payloads), 15)
            sums = release_ci.generate_sha256sums(assets)
            expected_lines = [
                f"{hashlib.sha256(payloads[name]).hexdigest()}  {name}"
                for name in sorted(payloads)
            ]
            self.assertEqual(sums.read_text(encoding="utf-8").splitlines(), expected_lines)
            # Re-running ignores the generated SHA256SUMS file itself.
            self.assertEqual(
                release_ci.generate_sha256sums(assets).read_text(encoding="utf-8").splitlines(),
                expected_lines,
            )

    def test_generate_sha256sums_rejects_missing_or_invalid_go_binaries(self) -> None:
        targets = (
            "darwin-arm64",
            "darwin-amd64",
            "linux-amd64",
            "linux-arm64",
            "windows-amd64.exe",
        )
        for kind in ("inferyardd", "inferyard"):
            for target in targets:
                missing_name = f"{kind}-v0.0.45-{target}"
                with self.subTest(kind=kind, missing=missing_name), tempfile.TemporaryDirectory() as td:
                    assets = Path(td) / "assets"
                    self._seed_release_assets(assets, version="0.0.45")
                    (assets / missing_name).unlink()
                    with self.assertRaisesRegex(SystemExit, f"missing required {kind}"):
                        release_ci.generate_sha256sums(assets)

                    # Even with 15 files total, a wrongly named replacement must be rejected.
                    (assets / "unexpected-extra.bin").write_bytes(b"extra")
                    with self.assertRaisesRegex(SystemExit, f"missing required {kind}"):
                        release_ci.generate_sha256sums(assets)

            with self.subTest(kind=kind, case="duplicate"), tempfile.TemporaryDirectory() as td:
                assets = Path(td) / "assets"
                self._seed_release_assets(assets, version="0.0.45")
                (assets / f"{kind}-v0.0.44-linux-amd64").write_bytes(b"dup")
                with self.assertRaisesRegex(SystemExit, f"duplicate {kind} release assets"):
                    release_ci.generate_sha256sums(assets)

            with self.subTest(kind=kind, case="missing_exe"), tempfile.TemporaryDirectory() as td:
                assets = Path(td) / "assets"
                self._seed_release_assets(assets, version="0.0.45")
                (assets / f"{kind}-v0.0.45-windows-amd64.exe").rename(
                    assets / f"{kind}-v0.0.45-windows-amd64"
                )
                with self.assertRaisesRegex(SystemExit, rf"{kind}-v\*-windows-amd64\.exe"):
                    release_ci.generate_sha256sums(assets)

            with self.subTest(kind=kind, case="version_mismatch"), tempfile.TemporaryDirectory() as td:
                assets = Path(td) / "assets"
                self._seed_release_assets(assets, version="0.0.45")
                (assets / f"{kind}-v0.0.45-linux-amd64").rename(
                    assets / f"{kind}-v0.0.44-linux-amd64"
                )
                with self.assertRaisesRegex(SystemExit, f"mismatched {kind} release versions"):
                    release_ci.generate_sha256sums(assets)

        # Cross-mismatch: all 5 inferyardd at 0.0.45, all 5 inferyard at 0.0.44.
        with tempfile.TemporaryDirectory() as td:
            assets = Path(td) / "assets"
            self._seed_release_assets(assets, version="0.0.45")
            for target in targets:
                (assets / f"inferyard-v0.0.45-{target}").rename(
                    assets / f"inferyard-v0.0.44-{target}"
                )
            with self.assertRaisesRegex(
                SystemExit,
                r"mismatched Go binary release versions: inferyardd=0\.0\.45 inferyard=0\.0\.44",
            ):
                release_ci.generate_sha256sums(assets)

    def test_generate_sha256sums_rejects_wrong_asset_count(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            assets = Path(td) / "assets"
            self._seed_release_assets(assets, version="0.0.45")
            (assets / "inferyard-studio-v0.0.45-darwin-arm64.dmg").unlink()
            with self.assertRaisesRegex(SystemExit, "expected 15 release assets"):
                release_ci.generate_sha256sums(assets)

        with tempfile.TemporaryDirectory() as td:
            assets = Path(td) / "assets"
            self._seed_release_assets(assets, version="0.0.45")
            (assets / "extra.bin").write_bytes(b"extra")
            with self.assertRaisesRegex(SystemExit, "expected 15 release assets"):
                release_ci.generate_sha256sums(assets)

    def test_required_go_binary_patterns_match_supported_targets_and_workflow(self) -> None:
        root = Path(__file__).resolve().parents[1]
        artifact_src = (
            root / "studio/internal/remotenode/upgrade_artifact.go"
        ).read_text(encoding="utf-8")
        block_match = re.search(
            r"var\s+SupportedInferyarddTargets\s*=\s*\[\]\[2\]string\{(.*?)\n\}",
            artifact_src,
            re.DOTALL,
        )
        self.assertIsNotNone(block_match)
        assert block_match is not None
        supported = set(
            re.findall(r'\{\s*"([^"]+)"\s*,\s*"([^"]+)"\s*\}', block_match.group(1))
        )
        self.assertTrue(supported)
        for prefix, patterns in (
            ("inferyardd", release_ci._REQUIRED_INFERYARDD_PATTERNS),
            ("inferyard", release_ci._REQUIRED_INFERYARD_PATTERNS),
        ):
            expected_labels = {
                f"{prefix}-v*-{target_os}-{target_arch}{'.exe' if target_os == 'windows' else ''}"
                for target_os, target_arch in supported
            }
            actual_labels = {label for label, _ in patterns}
            self.assertEqual(actual_labels, expected_labels)

        workflow_text = (root / ".github/workflows/release.yml").read_text(encoding="utf-8")
        for target_os, target_arch in supported:
            self.assertIn(f"{target_os}-{target_arch}", workflow_text)
        for snippet in (
            "./cmd/inferyard",
            "./cmd/inferyardd",
            "-X inferyard/internal/embedded.VersionOverride=${VERSION}",
            "studio/dist/studio-${{ matrix.target }}/inferyard-v${{ needs.metadata.outputs.version }}-*",
            "studio/dist/studio-${{ matrix.target }}/inferyardd-v${{ needs.metadata.outputs.version }}-*",
            "pypa/gh-action-pypi-publish@",
        ):
            self.assertIn(snippet, workflow_text)
        # VersionOverride must be passed to Studio, inferyardd, and standalone inferyard builds.
        self.assertGreaterEqual(
            workflow_text.count("-X inferyard/internal/embedded.VersionOverride=${VERSION}"),
            3,
        )
        # verify-cli-smoke must run for both transitional Python wheel and native Go CLI.
        self.assertGreaterEqual(workflow_text.count("verify-cli-smoke"), 2)


if __name__ == "__main__":
    unittest.main()

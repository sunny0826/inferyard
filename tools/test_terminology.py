"""Unit tests for tools/check_terminology.py."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import check_terminology as ct  # noqa: E402


class CheckTerminologyTests(unittest.TestCase):
    def _make_repo(self, tmp: Path, files: dict[str, str]) -> Path:
        for rel, content in files.items():
            full = tmp / rel
            full.parent.mkdir(parents=True, exist_ok=True)
            full.write_text(content, encoding="utf-8")
        return tmp

    def test_clean_real_repo_passes(self) -> None:
        self.assertEqual(ct.check_repo(ct.ROOT), [])

    def test_catches_banned_terms_in_studio_l10n_and_allows_placeholders(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = self._make_repo(
                Path(td),
                {
                    "studio/internal/l10n/locales/nodes/en.json": json.dumps(
                        {
                            "ok.placeholder": "Download to {node} for {bundle}",
                            "bad.node": "Remote node offline",
                            "bad.bundle": "Select a benchmark bundle",
                            "bad.jargon": "Close tunnel via node agent",
                        }
                    ),
                    "studio/internal/l10n/locales/nodes/zh-Hans.json": json.dumps(
                        {
                            "ok.placeholder": "下载到 {node} 的 {bundle}",
                            "bad.node": "远端节点离线",
                            "bad.jargon": "开始专项测评，可用余量 4 tokens",
                        }
                    ),
                    "studio/internal/l10n/locales/core_update/en.json": json.dumps(
                        {"ok.macos_app": "Not running from a .app bundle."}
                    ),
                },
            )
            violations = ct.check_repo(root)
            joined = "\n".join(violations)
            self.assertNotIn("ok.placeholder", joined)
            self.assertNotIn("ok.macos_app", joined)
            self.assertIn("ui-en-no-node", joined)
            self.assertIn("ui-en-no-bundle", joined)
            self.assertIn("ui-en-no-jargon", joined)
            self.assertIn("ui-no-node-zh", joined)
            self.assertIn("ui-no-zhuanxiang", joined)
            self.assertIn("ui-no-deprecated-zh-terms", joined)
            self.assertIn("zh-singular-token", joined)

    def test_catches_go_hardcoded_regressions(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = self._make_repo(
                Path(td),
                {
                    "studio/internal/pages/sample.go": (
                        'package pages\n'
                        'var a = "MLX-LM"\n'
                        'var b = "llama.cpp (PrismML)"\n'
                        'var c = "inferyard-sweep"\n'
                        'var d = "%.1fG"\n'
                    ),
                    "studio/internal/pages/sample_test.go": 'package pages\nvar x = "MLX-LM"\n',
                    "studio/internal/mcp/sample.go": 'package mcp\nvar y = "MLX-LM"\n',
                    "studio/internal/l10n/sample.go": 'package l10n\nvar z = "MLX-LM"\n',
                    "studio/internal/dots/sample.go": 'package dots\nvar w = "MLX-LM"\n',
                },
            )
            violations = ct.check_repo(root)
            joined = "\n".join(violations)
            self.assertNotIn("sample_test.go", joined)
            self.assertNotIn("internal/l10n/", joined)
            self.assertNotIn("internal/dots/", joined)
            self.assertIn("internal/mcp/sample.go", joined)
            self.assertIn("mlx-lm-lowercase", joined)
            self.assertIn("go-no-unlocalized-prismml", joined)
            self.assertIn("go-no-sweep-filename", joined)
            self.assertIn("go-no-gib-typo", joined)

    def test_catches_docs_reports_and_data_violations_and_preserves_schema_unit(self) -> None:
        with tempfile.TemporaryDirectory() as td:
            root = self._make_repo(
                Path(td),
                {
                    "README.md": "Open Studio Tasks page for Strata Pack.\n",
                    "tools/README.md": "Start from the Studio Services page.\n",
                    "AGENTS.md": "Use 评测 everywhere.\n",
                    "report/sample-report.md": "侧车 MTP 掉 2 题，速度 10 token/s，共 192 tokens。\n",
                    "report/glossary.md": "64k / 128k 逐题基准测试 输出内部推理过程\n",
                    "internal/embedded/data/metrics.json": json.dumps(
                        [
                            {"id": "L04", "unit": "token/s", "aggregation": "ok tok/s"},
                            {"id": "N04", "unit": "token/s", "aggregation": "bad token/s 评测"},
                        ],
                        ensure_ascii=False,
                    ),
                    "README.zh-CN.md": "这里允许显式豁免：评测 <!-- terminology-ok -->\n",
                    "studio/internal/pages/sample_probe.go": 'package pages\n// 测试夹具。\n',
                },
            )
            violations = ct.check_repo(root)
            joined = "\n".join(violations)
            self.assertIn("no-stale-nav", joined)
            self.assertIn("tools/README.md:1: [no-stale-nav] matched 'Studio Services page'", joined)
            self.assertIn("AGENTS.md:1: [no-pingce]", joined)
            self.assertIn("polystrata-pack-name", joined)
            self.assertIn("no-colloquial-slang", joined)
            self.assertIn("sample_probe.go:2: [no-colloquial-slang] matched '夹具'", joined)
            self.assertIn("rate-unit-no-singular-token-per-sec", joined)
            self.assertIn("zh-singular-token", joined)
            self.assertIn("glossary-self-consistency", joined)
            self.assertIn("no-pingce", joined)
            self.assertNotIn("README.zh-CN.md", joined)
            self.assertNotIn("[0].unit", joined)


if __name__ == "__main__":
    unittest.main()

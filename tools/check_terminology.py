#!/usr/bin/env python3
"""Repository-wide terminology, bilingual copy, and jargon lint gate.

Enforces the canonical bilingual standard in ``report/glossary.md`` across:
- Studio l10n catalogs (``studio/internal/l10n/locales/*/{en,zh-Hans}.json``)
- Studio production Go UI code (``studio/internal/{pages,core}/**/*.go``)
- Benchmark reports (``report/*.md``) and user-facing documentation
- Benchmark catalog and CLI bundled data/help copy
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from dataclasses import dataclass
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
OPT_OUT_MARKER = "terminology-ok"
PLACEHOLDER_RE = re.compile(r"\{[a-zA-Z0-9_]+\}")


@dataclass(frozen=True)
class Rule:
    rule_id: str
    pattern: re.Pattern[str]
    message: str
    scopes: frozenset[str]
    skip_files: frozenset[str] = frozenset()


def _rx(expr: str, flags: int = 0) -> re.Pattern[str]:
    return re.compile(expr, flags)


RULES: tuple[Rule, ...] = (
    # Global glossary rules across user-facing prose, l10n, docs, and bundled data
    Rule(
        "no-pingce",
        _rx(r"评测"),
        "use standard term '测评' instead of '评测' (report/glossary.md)",
        frozenset({"l10n_zh", "docs", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "mlx-lm-lowercase",
        _rx(r"\bMLX-LM\b"),
        "use lowercase 'mlx-lm' instead of 'MLX-LM' (report/glossary.md)",
        frozenset({"l10n_en", "l10n_zh", "docs", "reports", "data", "cli_py", "studio_go"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "polystrata-pack-name",
        _rx(r"\bStrata Pack\b"),
        "use 'PolyStrata Pack' / 'PolyStrata 模型包' instead of 'Strata Pack' (report/glossary.md)",
        frozenset({"l10n_en", "l10n_zh", "docs", "reports", "data", "cli_py"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "no-reasoning-mode-zh",
        _rx(r"推理模式"),
        "use '思考模式' instead of '推理模式' (report/glossary.md)",
        frozenset({"l10n_zh", "docs", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "rate-unit-tok-s",
        _rx(r"\btokens/s\b|decode\s+t/s|有效\s*t/s"),
        "use 'tok/s' in user-facing copy and docs (report/glossary.md)",
        frozenset({"l10n_en", "l10n_zh", "docs", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "rate-unit-no-singular-token-per-sec",
        _rx(r"\btoken/s\b"),
        "use 'tok/s' in UI, reports, and prose descriptions (report/glossary.md)",
        frozenset({"l10n_en", "l10n_zh", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "no-colloquial-slang",
        _rx(r"爆显存|炸显存|吐字|跑分|降智|满血|残血|阉割|翻车|劝退|拉胯|拉跨|侧车\s*MTP|掉\s*\d+\s*题"),
        "avoid colloquial hardware/LLM slang in copy, docs, and reports (report/glossary.md)",
        frozenset({"l10n_zh", "docs", "reports", "data"}),
    ),
    Rule(
        "no-dense-zh",
        _rx(r"稠密(?:模型|\s*/\s*MoE|\s+MLX)"),
        "use '全参数模型' / '全参数' instead of '稠密' (report/glossary.md)",
        frozenset({"l10n_zh", "docs", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "no-hybrid-offload-zh",
        _rx(r"混合卸载"),
        "use 'CPU+GPU 混合运行' instead of '混合卸载' (report/glossary.md)",
        frozenset({"l10n_zh", "docs", "reports", "data"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "no-stale-nav",
        _rx(r"Studio Tasks page|Studio 任务页|引擎页一键更新"),
        "stale Studio navigation reference; use Services / Benchmarks / Library / Reports",
        frozenset({"l10n_en", "l10n_zh", "docs"}),
    ),
    # Chinese singular token rule
    Rule(
        "zh-singular-token",
        _rx(r"[（(]tokens[）)]|\d+\s*tokens\b"),
        "use singular 'token' in Chinese prose instead of plural 'tokens' (report/glossary.md)",
        frozenset({"l10n_zh_prod", "reports"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    # Studio production zh-Hans UI rules (excludes ui_debug preview fixtures)
    Rule(
        "ui-no-zhuanxiang",
        _rx(r"专项测评|专项历史|专项任务|专项结果|专项题库|专项逐次|专项已完成|专项六项|SVG\s*绘图专项"),
        "use '长上下文速度' or explicit task set name instead of internal shorthand '专项'",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-slot-jargon",
        _rx(r"(?:并发|并行)槽位"),
        "use '最大并发数' instead of '并发槽位/并行槽位' (report/glossary.md)",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-offload-zh",
        _rx(r"卸载层数"),
        "use 'GPU 层数' instead of '卸载层数' (report/glossary.md)",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-orphan-jargon",
        _rx(r"孤儿进程"),
        "use '遗留服务' instead of '孤儿进程' (report/glossary.md)",
        frozenset({"l10n_zh_prod", "l10n_zh"}),
        skip_files=frozenset({"report/glossary.md"}),
    ),
    Rule(
        "ui-no-node-zh",
        _rx(r"节点"),
        "use '机器' instead of '节点' in Studio UI copy (report/glossary.md)",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-catalog-engine-collision",
        _rx(r"目录引擎"),
        "use '可下载引擎' instead of '目录引擎' (report/glossary.md)",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-raw-en-in-zh",
        _rx(r"节点\s*agent|前往\s*Release|INFERYARD BENCHMARK|明文\s*token|运行时\s*profile|Python\s+wheel"),
        "replace untranslated engineering term in Chinese Studio UI copy",
        frozenset({"l10n_zh_prod"}),
    ),
    Rule(
        "ui-no-deprecated-zh-terms",
        _rx(r"可用余量|开启引擎|最近心跳|断开隧道|代理源站|推理速度"),
        "use standard Studio glossary term (可用内存/启动引擎/最近在线/关闭映射/代理地址/速度)",
        frozenset({"l10n_zh_prod"}),
    ),
    # Studio production English UI rules
    Rule(
        "ui-en-no-bundle",
        _rx(r"\bbundles?\b", re.IGNORECASE),
        "use 'task set' / 'Task Set' instead of 'bundle' in Studio UI (report/glossary.md)",
        frozenset({"l10n_en_prod_non_macos_app"}),
    ),
    Rule(
        "ui-en-no-node",
        _rx(r"\bnodes?\b", re.IGNORECASE),
        "use 'machine' / 'Machine' instead of 'node' in Studio UI (report/glossary.md)",
        frozenset({"l10n_en_prod"}),
    ),
    Rule(
        "ui-en-no-jargon",
        _rx(r"GPU Offload|Close tunnel|Last Heartbeat|node agent|zh-core accuracy|smoke tests"),
        "use standard glossary term in English Studio UI (report/glossary.md)",
        frozenset({"l10n_en_prod"}),
    ),
    # Studio production Go rules
    Rule(
        "go-no-unlocalized-prismml",
        _rx(r'"llama\.cpp \(PrismML\)"'),
        "localize llama.cpp (PrismML Fork) via l10n instead of hardcoding in Go",
        frozenset({"studio_go"}),
    ),
    Rule(
        "go-no-sweep-filename",
        _rx(r'"inferyard-sweep"'),
        "use 'inferyard-best-config' instead of internal 'inferyard-sweep' in exported filenames",
        frozenset({"studio_go"}),
    ),
    Rule(
        "go-no-gib-typo",
        _rx(r"%\.\dfG\b"),
        "use 'GiB' instead of shorthand 'G' for binary memory readouts",
        frozenset({"studio_go"}),
    ),
    # Docs & reports jargon rules
    Rule(
        "doc-no-sweep-ui-jargon",
        _rx(r"Sweep 调优|Best Config\*\* sweep"),
        "use '最佳配置' / 'Best Config' instead of internal term 'sweep'",
        frozenset({"docs", "reports"}),
    ),
    Rule(
        "doc-no-ops-jargon",
        _rx(r"纳管|保真(?:执行|测评)"),
        "replace internal ops slang ('纳管'/'保真') with plain wording",
        frozenset({"docs", "reports"}),
    ),
    # Glossary self-consistency checks
    Rule(
        "glossary-self-consistency",
        _rx(r"64k\s*/\s*128k|内部推理过程|逐题基准测试"),
        "report/glossary.md must obey its own capitalization and terminology rules",
        frozenset({"glossary"}),
    ),
)


def _active_rules(scopes: set[str], rel_path: str) -> list[Rule]:
    return [r for r in RULES if (r.scopes & scopes) and rel_path not in r.skip_files]


def _check_text(
    rel_path: str, text: str, scopes: set[str], *, strip_placeholders: bool = False
) -> list[str]:
    rules = _active_rules(scopes, rel_path)
    if not rules:
        return []
    violations: list[str] = []
    for lineno, line in enumerate(text.splitlines(), 1):
        if OPT_OUT_MARKER in line:
            continue
        target = PLACEHOLDER_RE.sub("", line) if strip_placeholders else line
        for rule in rules:
            m = rule.pattern.search(target)
            if m:
                violations.append(
                    f"{rel_path}:{lineno}: [{rule.rule_id}] matched {m.group(0)!r} — {rule.message}"
                )
    return violations


def _check_json_l10n(root: Path, path: Path) -> list[str]:
    rel = path.relative_to(root).as_posix()
    domain = path.parent.name
    lang = path.stem  # en or zh-Hans
    is_preview = domain == "preview"

    scopes: set[str] = set()
    if lang == "zh-Hans":
        scopes.add("l10n_zh")
        if not is_preview:
            scopes.add("l10n_zh_prod")
    elif lang == "en":
        scopes.add("l10n_en")
        if not is_preview:
            scopes.add("l10n_en_prod")
            if domain != "core_update":
                scopes.add("l10n_en_prod_non_macos_app")

    rules = _active_rules(scopes, rel)
    if not rules:
        return []

    data = json.loads(path.read_text(encoding="utf-8"))
    violations: list[str] = []
    for key, val in data.items():
        if not isinstance(val, str):
            continue
        # Strip ICU placeholders like {node}, {bundle} before checking English/Chinese text.
        cleaned = PLACEHOLDER_RE.sub("", val)
        for rule in rules:
            # Skip preview scene keys residing in non-preview domains (e.g. nodes/preview.scene.*)
            if key.startswith("preview.") and rule.rule_id in {"ui-en-no-node", "ui-no-node-zh"}:
                continue
            m = rule.pattern.search(cleaned)
            if m:
                violations.append(
                    f"{rel} ({key}): [{rule.rule_id}] matched {m.group(0)!r} — {rule.message}"
                )
    return violations


def _iter_json_strings(obj: object, path_prefix: str = "", *, skip_keys: frozenset[str] = frozenset()):
    if isinstance(obj, dict):
        for k, v in obj.items():
            if k in skip_keys:
                continue
            next_prefix = f"{path_prefix}.{k}" if path_prefix else str(k)
            yield from _iter_json_strings(v, next_prefix, skip_keys=skip_keys)
    elif isinstance(obj, list):
        for idx, item in enumerate(obj):
            yield from _iter_json_strings(item, f"{path_prefix}[{idx}]", skip_keys=skip_keys)
    elif isinstance(obj, str):
        yield path_prefix, obj


def _check_data_json(root: Path, path: Path, *, skip_keys: frozenset[str] = frozenset()) -> list[str]:
    rel = path.relative_to(root).as_posix()
    rules = _active_rules({"data"}, rel)
    data = json.loads(path.read_text(encoding="utf-8"))
    violations: list[str] = []
    for json_path, val in _iter_json_strings(data, skip_keys=skip_keys):
        for rule in rules:
            m = rule.pattern.search(val)
            if m:
                violations.append(
                    f"{rel} ({json_path}): [{rule.rule_id}] matched {m.group(0)!r} — {rule.message}"
                )
    return violations


def _collect_doc_paths(root: Path) -> list[tuple[Path, set[str]]]:
    targets: list[tuple[Path, set[str]]] = []
    static_docs = [
        "README.md",
        "README.zh-CN.md",
        "DESIGN.md",
        "CONTRIBUTING.md",
        "studio/README.md",
        "studio/tests/e2e/README.md",
        "studio/tests/ui/README.md",
        "cli/README.md",
        "cli/README.zh-CN.md",
        "cli/CONTRIBUTING.md",
        "cli/scripts/README.md",
        "benchmarks/README.md",
    ]
    for rel in static_docs:
        p = root / rel
        if p.is_file():
            targets.append((p, {"docs"}))

    cli_docs = root / "cli" / "docs"
    if cli_docs.is_dir():
        for p in sorted(cli_docs.rglob("*.md")):
            if "changelog-archive" in p.name:
                continue
            targets.append((p, {"docs"}))

    report_dir = root / "report"
    if report_dir.is_dir():
        for p in sorted(report_dir.glob("*.md")):
            scopes = {"reports", "glossary"} if p.name == "glossary.md" else {"reports"}
            targets.append((p, scopes))

    return targets


def check_repo(root: Path) -> list[str]:
    violations: list[str] = []

    # 1. Studio l10n catalogs
    locales_dir = root / "studio" / "internal" / "l10n" / "locales"
    if locales_dir.is_dir():
        for p in sorted(locales_dir.glob("*/*.json")):
            violations.extend(_check_json_l10n(root, p))

    # 2. Studio production Go UI files
    for sub in ("pages", "core"):
        go_dir = root / "studio" / "internal" / sub
        if not go_dir.is_dir():
            continue
        for p in sorted(go_dir.rglob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            rel = p.relative_to(root).as_posix()
            violations.extend(_check_text(rel, p.read_text(encoding="utf-8"), {"studio_go"}))

    # 3. Markdown docs and benchmark reports
    for p, scopes in _collect_doc_paths(root):
        rel = p.relative_to(root).as_posix()
        violations.extend(_check_text(rel, p.read_text(encoding="utf-8"), scopes))

    # 4. Bundled catalogs & CLI user-facing data
    for rel, skip_keys in (
        ("benchmarks/catalog.json", frozenset()),
        ("cli/src/inferyard/data/methods.json", frozenset()),
        ("cli/src/inferyard/data/metrics.json", frozenset({"unit"})),
    ):
        p = root / rel
        if p.is_file():
            violations.extend(_check_data_json(root, p, skip_keys=skip_keys))

    # 5. CLI command help & standalone server help strings
    cli_py_paths: list[Path] = []
    cmd_dir = root / "cli" / "src" / "inferyard" / "cli" / "commands"
    if cmd_dir.is_dir():
        cli_py_paths.extend(sorted(cmd_dir.glob("*.py")))
    mlx_srv = root / "cli" / "src" / "inferyard" / "data" / "engine_fit" / "mlx_server.py"
    if mlx_srv.is_file():
        cli_py_paths.append(mlx_srv)
    for p in cli_py_paths:
        rel = p.relative_to(root).as_posix()
        violations.extend(_check_text(rel, p.read_text(encoding="utf-8"), {"cli_py"}))

    return violations


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--root", type=Path, default=ROOT, help="Repository root")
    args = parser.parse_args(argv)

    violations = check_repo(args.root.resolve())
    if violations:
        print(
            f"Terminology & copy lint failed ({len(violations)} issue(s)); "
            "see report/glossary.md:",
            file=sys.stderr,
        )
        for item in violations:
            print(f"  - {item}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

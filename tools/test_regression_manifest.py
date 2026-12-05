from __future__ import annotations

import json
import re
import sys
import tomllib
import unittest
from pathlib import Path

TOOLS_DIR = Path(__file__).resolve().parent
ROOT = TOOLS_DIR.parent
MANIFEST_PATH = TOOLS_DIR / "regression_manifest.json"
MISE_PATH = ROOT / "mise.toml"

sys.path.insert(0, str(TOOLS_DIR))
import regress_hardware  # noqa: E402

INVARIANT_ID_RE = re.compile(r"^INV-[A-Z][A-Z0-9]+-\d{2}$")
PY_DEF_RE = re.compile(r"^\s*(?:async\s+)?def\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(", re.M)
GO_FUNC_RE = re.compile(r"^func\s+(?:\([^)]*\)\s*)?([A-Za-z_][A-Za-z0-9_]*)\s*\(", re.M)
SWIFT_FUNC_RE = re.compile(r"\bfunc\s+([A-Za-z_][A-Za-z0-9_]*)\s*\(")


def _load_manifest() -> dict:
    return json.loads(MANIFEST_PATH.read_text(encoding="utf-8"))


def _load_mise_tasks() -> set[str]:
    data = tomllib.loads(MISE_PATH.read_text(encoding="utf-8"))
    tasks = data.get("tasks", {})
    return set(tasks.keys())


def _extract_workflow_jobs(workflow_path: Path) -> set[str]:
    jobs: set[str] = set()
    in_jobs = False
    for raw_line in workflow_path.read_text(encoding="utf-8").splitlines():
        if raw_line.startswith("jobs:"):
            in_jobs = True
            continue
        if in_jobs and raw_line and not raw_line[0].isspace() and not raw_line.startswith("#"):
            in_jobs = False
        if not in_jobs:
            continue
        match = re.match(r"^  ([A-Za-z0-9_-]+):\s*$", raw_line)
        if match:
            jobs.add(match.group(1))
    return jobs


def _extract_defined_symbols(file_path: Path) -> set[str]:
    text = file_path.read_text(encoding="utf-8")
    suffix = file_path.suffix
    if suffix == ".py":
        return set(PY_DEF_RE.findall(text))
    if suffix == ".go":
        return set(GO_FUNC_RE.findall(text))
    if suffix == ".swift":
        return set(SWIFT_FUNC_RE.findall(text))
    raise AssertionError(f"Unsupported evidence file suffix for symbol extraction: {file_path}")


class RegressionManifestTests(unittest.TestCase):
    def test_manifest_schema_domains_and_unique_ids(self) -> None:
        manifest = _load_manifest()
        self.assertEqual(manifest.get("schema_version"), 1)
        tiers = manifest.get("tiers")
        self.assertIsInstance(tiers, dict)
        self.assertEqual(set(tiers.keys()), {"L0", "L1", "L2", "L3"})

        invariants = manifest.get("invariants")
        self.assertIsInstance(invariants, list)
        self.assertGreaterEqual(len(invariants), 30)

        seen_ids: set[str] = set()
        domains: set[str] = set()
        for entry in invariants:
            inv_id = entry.get("id", "")
            self.assertRegex(inv_id, INVARIANT_ID_RE, f"invalid invariant id: {inv_id!r}")
            self.assertNotIn(inv_id, seen_ids, f"duplicate invariant id: {inv_id}")
            seen_ids.add(inv_id)

            tier = entry.get("tier")
            self.assertIn(tier, tiers, f"{inv_id}: unknown tier {tier!r}")
            domain = entry.get("domain", "")
            self.assertTrue(isinstance(domain, str) and domain.strip(), f"{inv_id}: empty domain")
            domains.add(domain)

            summary = entry.get("summary", "")
            self.assertTrue(isinstance(summary, str) and len(summary.strip()) >= 12, f"{inv_id}: weak summary")
            self.assertTrue(entry.get("entrypoints"), f"{inv_id}: missing entrypoints")
            self.assertTrue(entry.get("evidence"), f"{inv_id}: missing evidence")

        self.assertEqual(len(domains), 12, f"expected 12 regression domains, got {sorted(domains)}")

    def test_manifest_entrypoints_exist_in_mise_and_workflows(self) -> None:
        manifest = _load_manifest()
        mise_tasks = _load_mise_tasks()
        workflow_jobs_cache: dict[Path, set[str]] = {}

        for entry in manifest["invariants"]:
            inv_id = entry["id"]
            for ep in entry["entrypoints"]:
                if ep.startswith("mise:"):
                    task_name = ep.removeprefix("mise:")
                    self.assertIn(
                        task_name,
                        mise_tasks,
                        f"{inv_id}: mise task {task_name!r} not found in mise.toml",
                    )
                elif ep.startswith("workflow:"):
                    spec = ep.removeprefix("workflow:")
                    self.assertIn("::", spec, f"{inv_id}: malformed workflow entrypoint {ep!r}")
                    rel_path, job_name = spec.split("::", 1)
                    wf_path = ROOT / rel_path
                    self.assertTrue(wf_path.is_file(), f"{inv_id}: missing workflow {rel_path}")
                    if wf_path not in workflow_jobs_cache:
                        workflow_jobs_cache[wf_path] = _extract_workflow_jobs(wf_path)
                    self.assertIn(
                        job_name,
                        workflow_jobs_cache[wf_path],
                        f"{inv_id}: job {job_name!r} not found in {rel_path}",
                    )
                else:
                    self.fail(f"{inv_id}: unsupported entrypoint prefix in {ep!r}")

    def test_manifest_evidence_files_and_symbols_exist(self) -> None:
        manifest = _load_manifest()
        symbol_cache: dict[Path, set[str]] = {}

        for entry in manifest["invariants"]:
            inv_id = entry["id"]
            for item in entry["evidence"]:
                rel_path = item.get("file", "")
                symbols = item.get("symbols", [])
                self.assertTrue(rel_path, f"{inv_id}: empty evidence file")
                self.assertTrue(symbols, f"{inv_id}: empty evidence symbols for {rel_path}")

                full_path = ROOT / rel_path
                self.assertTrue(full_path.is_file(), f"{inv_id}: missing evidence file {rel_path}")
                if full_path not in symbol_cache:
                    symbol_cache[full_path] = _extract_defined_symbols(full_path)
                defined = symbol_cache[full_path]
                for sym in symbols:
                    self.assertIn(
                        sym,
                        defined,
                        f"{inv_id}: symbol {sym!r} not defined in {rel_path}",
                    )

    def test_hardware_orchestrator_matches_mise_and_manifest(self) -> None:
        manifest = _load_manifest()
        manifest_ids = {entry["id"] for entry in manifest["invariants"]}
        mise_tasks = _load_mise_tasks()
        seen_names: set[str] = set()

        for suite in regress_hardware.SUITES:
            self.assertNotIn(suite.name, seen_names, f"duplicate hardware suite {suite.name}")
            seen_names.add(suite.name)
            self.assertIn(suite.task, mise_tasks, f"hardware suite {suite.name}: missing mise task {suite.task}")
            self.assertTrue(suite.invariants, f"hardware suite {suite.name}: missing invariants")
            for inv_id in suite.invariants:
                self.assertIn(inv_id, manifest_ids, f"hardware suite {suite.name}: unknown {inv_id}")
            for prof in suite.profiles:
                self.assertIn(prof, regress_hardware.PROFILES, f"hardware suite {suite.name}: invalid profile {prof}")


if __name__ == "__main__":
    unittest.main()

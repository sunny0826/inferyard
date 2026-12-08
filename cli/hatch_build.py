"""Hatch build hook to include root benchmarks/ and models/ into wheel and sdist artifacts."""

from pathlib import Path

from hatchling.builders.hooks.plugin.interface import BuildHookInterface


class CustomBuildHook(BuildHookInterface):
    def initialize(self, version, build_data):
        root = Path(self.root)
        force_include = build_data.setdefault("force_include", {})
        self._include_benchmarks(root, force_include)
        self._include_models(root, force_include)

    def _include_benchmarks(self, root: Path, force_include: dict[str, str]) -> None:
        candidates = (root / "benchmarks", root.parent / "benchmarks")
        source = next((path for path in candidates if (path / "catalog.json").is_file()), None)
        if source is None:
            raise FileNotFoundError("benchmarks/catalog.json not found for packaging")

        if self.target_name == "wheel":
            prefix = "inferyard/data/benchmarks"
            force_include[str(source / "catalog.json")] = f"{prefix}/catalog.json"
            for bundle_file in sorted((source / "bundles").glob("*.json")):
                force_include[str(bundle_file)] = f"{prefix}/bundles/{bundle_file.name}"
        elif self.target_name == "sdist":
            force_include[str(source / "catalog.json")] = "benchmarks/catalog.json"
            readme = source / "README.md"
            if readme.is_file():
                force_include[str(readme)] = "benchmarks/README.md"
            for bundle_file in sorted((source / "bundles").glob("*.json")):
                force_include[str(bundle_file)] = f"benchmarks/bundles/{bundle_file.name}"

    def _include_models(self, root: Path, force_include: dict[str, str]) -> None:
        candidates = (root / "models", root.parent / "models")
        source = next((path for path in candidates if (path / "catalog.json").is_file()), None)
        if source is None:
            raise FileNotFoundError("models/catalog.json not found for packaging")

        evidence_dir = source / "evidence"
        evidence_files = sorted(evidence_dir.glob("*.json")) if evidence_dir.is_dir() else []
        if self.target_name == "wheel":
            prefix = "inferyard/data/models"
            force_include[str(source / "catalog.json")] = f"{prefix}/catalog.json"
            for ev_file in evidence_files:
                force_include[str(ev_file)] = f"{prefix}/evidence/{ev_file.name}"
        elif self.target_name == "sdist":
            force_include[str(source / "catalog.json")] = "models/catalog.json"
            for ev_file in evidence_files:
                force_include[str(ev_file)] = f"models/evidence/{ev_file.name}"

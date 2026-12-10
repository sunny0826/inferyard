"""Build and validate a single catalog.bundle.json from root models/."""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
from datetime import UTC, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
CLI_SRC = ROOT / "cli" / "src"
if str(CLI_SRC) not in sys.path:
    sys.path.insert(0, str(CLI_SRC))

from inferyard.catalog.loader import validate_catalog  # noqa: E402


def _read_evidence_map(evidence_dir: Path) -> dict[str, list[dict[str, object]]]:
    ev_map: dict[str, list[dict[str, object]]] = {}
    if not evidence_dir.is_dir():
        return ev_map
    for path in sorted(evidence_dir.glob("*.json")):
        doc = json.loads(path.read_text(encoding="utf-8"))
        artifact_id = doc.get("artifact_id")
        entries = doc.get("entries")
        if isinstance(artifact_id, str) and artifact_id and isinstance(entries, list):
            ev_map[artifact_id] = [e for e in entries if isinstance(e, dict)]
    return ev_map


def build_bundle(models_dir: Path) -> tuple[bytes, dict[str, object]]:
    catalog_path = models_dir / "catalog.json"
    catalog = json.loads(catalog_path.read_text(encoding="utf-8"))
    evidence = _read_evidence_map(models_dir / "evidence")
    errors = validate_catalog(catalog, evidence_map=evidence)
    if errors:
        raise ValueError("catalog validation failed:\n" + "\n".join(errors[:20]))
    envelope = {"catalog": catalog, "evidence": evidence}
    raw = (json.dumps(envelope, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    meta: dict[str, object] = {
        "schema_version": 1,
        "definition": "catalog-bundle-meta.v1",
        "sha256": hashlib.sha256(raw).hexdigest(),
        "bytes": len(raw),
        "family_count": len(catalog.get("models", [])),
        "evidence_artifact_count": len(evidence),
        "generated_at": datetime.now(UTC).isoformat(),
    }
    return raw, meta


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Build validated catalog.bundle.json from models/.")
    parser.add_argument("--models-dir", type=Path, default=ROOT / "models")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--sha256-out", type=Path)
    parser.add_argument("--meta-out", type=Path)
    parser.add_argument("--source-commit", default="")
    args = parser.parse_args(argv)

    raw, meta = build_bundle(args.models_dir)
    if args.source_commit:
        meta["source_commit"] = args.source_commit

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_bytes(raw)
    if args.sha256_out is not None:
        args.sha256_out.parent.mkdir(parents=True, exist_ok=True)
        args.sha256_out.write_text(f"{meta['sha256']}  {args.out.name}\n", encoding="utf-8")
    if args.meta_out is not None:
        args.meta_out.parent.mkdir(parents=True, exist_ok=True)
        args.meta_out.write_text(json.dumps(meta, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")

    print(json.dumps({"out": str(args.out), **meta}, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

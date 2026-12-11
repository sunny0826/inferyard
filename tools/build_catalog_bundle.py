#!/usr/bin/env python3
"""Thin wrapper delegating catalog bundle builds to the Go CLI."""

from __future__ import annotations

import argparse
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Build validated catalog.bundle.json from models/.")
    parser.add_argument("--models-dir", type=Path, default=ROOT / "models")
    parser.add_argument("--out", type=Path, required=True)
    parser.add_argument("--sha256-out", type=Path)
    parser.add_argument("--meta-out", type=Path)
    parser.add_argument("--source-commit", default="")
    args = parser.parse_args(argv)

    cmd = [
        "go",
        "run",
        "./cmd/inferyard",
        "catalog",
        "build-bundle",
        "--models-dir",
        str(args.models_dir),
        "--out",
        str(args.out),
    ]
    if args.sha256_out is not None:
        cmd.extend(["--sha256-out", str(args.sha256_out)])
    if args.meta_out is not None:
        cmd.extend(["--meta-out", str(args.meta_out)])
    if args.source_commit:
        cmd.extend(["--source-commit", args.source_commit])

    return subprocess.run(cmd, cwd=ROOT, check=False).returncode


if __name__ == "__main__":
    raise SystemExit(main())

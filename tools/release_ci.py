#!/usr/bin/env python3
"""Release workflow CI helper subcommands extracted from .github/workflows/release.yml."""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import tomllib
import urllib.error
import urllib.request
from pathlib import Path


def _write_github_output(values: dict[str, str], output_path: str | None = None) -> None:
    target = output_path or os.environ.get("GITHUB_OUTPUT", "")
    if not target:
        return
    with Path(target).open("a", encoding="utf-8") as out:
        for key, val in values.items():
            out.write(f"{key}={val}\n")


def validate_version(
    root: Path,
    *,
    event_name: str,
    ref: str,
    ref_type: str,
    ref_name: str,
) -> dict[str, str]:
    cli_version = tomllib.loads(
        (root / "cli/pyproject.toml").read_text(encoding="utf-8")
    )["project"]["version"]
    if not re.fullmatch(r"\d+\.\d+\.\d+", cli_version):
        raise SystemExit(f"invalid cli version (expected X.Y.Z): {cli_version}")
    init_match = re.search(
        r"^__version__\s*=\s*['\"]([^'\"]+)['\"]",
        (root / "cli/src/inferyard/__init__.py").read_text(encoding="utf-8"),
        re.M,
    )
    if not init_match:
        raise SystemExit("__version__ missing in cli/src/inferyard/__init__.py")
    init_version = init_match.group(1)
    studio_version_path = root / "studio/VERSION"
    if not studio_version_path.is_file():
        raise SystemExit("studio version missing in studio/VERSION")
    studio_version = studio_version_path.read_text(encoding="utf-8").strip()
    if not studio_version:
        raise SystemExit("studio version missing in studio/VERSION")
    if not re.fullmatch(r"\d+\.\d+\.\d+", studio_version):
        raise SystemExit(
            f"invalid studio version in studio/VERSION (expected X.Y.Z): {studio_version}"
        )
    if len({cli_version, init_version, studio_version}) != 1:
        raise SystemExit(
            f"version mismatch: cli={cli_version} init={init_version} studio={studio_version}"
        )
    expected_tag = f"v{cli_version}"
    if ref_type == "tag" and ref_name != expected_tag:
        raise SystemExit(f"tag mismatch: ref={ref_name} expected={expected_tag}")
    is_release_tag = ref == f"refs/tags/{expected_tag}"
    is_main_branch = ref == "refs/heads/main"
    is_tag_push = event_name == "push" and is_release_tag
    allow_release = is_tag_push or (
        event_name == "workflow_dispatch" and (is_main_branch or is_release_tag)
    )
    if event_name == "push" and not is_tag_push:
        raise SystemExit(f"unexpected push ref: {ref} expected=refs/tags/{expected_tag}")
    return {
        "version": cli_version,
        "tag": expected_tag,
        "allow_release": str(allow_release).lower(),
        "is_tag_push": str(is_tag_push).lower(),
    }


def select_darwin_runner(
    *,
    token: str,
    repo: str,
    self_hosted_var: str,
    opener=urllib.request.urlopen,
) -> tuple[dict[str, str], str]:
    use_self_hosted = False
    reason = "default macos-15"
    token = token.strip()
    if token:
        url = f"https://api.github.com/repos/{repo}/actions/runners"
        req = urllib.request.Request(
            url,
            headers={
                "Authorization": f"Bearer {token}",
                "Accept": "application/vnd.github+json",
                "X-GitHub-Api-Version": "2022-11-28",
                "User-Agent": "inferyard-release-workflow",
            },
        )
        try:
            with opener(req, timeout=10) as resp:
                payload = json.loads(resp.read().decode("utf-8"))
            runners = payload.get("runners") or []
            required_labels = {"self-hosted", "macOS", "ARM64"}
            online = any(
                r.get("status") == "online"
                and required_labels.issubset({lbl.get("name") for lbl in (r.get("labels") or [])})
                for r in runners
            )
            if online:
                use_self_hosted = True
                reason = "self-hosted macOS ARM64 runner is online (API check)"
            else:
                reason = (
                    "self-hosted macOS ARM64 runner is offline (API check); falling back to macos-15"
                )
        except (OSError, urllib.error.URLError, ValueError, KeyError, TypeError, AttributeError) as exc:
            reason = f"runner API check failed ({exc}); falling back to macos-15"
    elif self_hosted_var.strip().lower() == "true":
        use_self_hosted = True
        reason = "vars.MACOS_SELF_HOSTED_RUNNER=true"

    runner_json = json.dumps(["self-hosted", "macOS", "ARM64"] if use_self_hosted else "macos-15")
    return {"runner_json": runner_json, "is_self_hosted": str(use_self_hosted).lower()}, reason


def verify_cli_smoke(runner_temp: Path, expected_version: str) -> None:
    versions = json.loads((runner_temp / "versions.json").read_text(encoding="utf-8"))
    schema = json.loads((runner_temp / "studio_report.schema.json").read_text(encoding="utf-8"))
    if versions.get("tool_version") != expected_version:
        raise SystemExit(f"tool_version mismatch: {versions}")
    if not schema.get("$id"):
        raise SystemExit(f"schema missing $id: {schema}")


def verify_dmg_entries(mount_point: Path) -> None:
    entries = sorted(p.name for p in mount_point.iterdir() if not p.name.startswith("."))
    if entries != ["Applications", "InferYard Studio.app"]:
        raise SystemExit(f"unexpected DMG entries: {entries}")


_REQUIRED_INFERYARDD_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("inferyardd-v*-darwin-arm64", re.compile(r"^inferyardd-v(\d+\.\d+\.\d+)-darwin-arm64$")),
    ("inferyardd-v*-darwin-amd64", re.compile(r"^inferyardd-v(\d+\.\d+\.\d+)-darwin-amd64$")),
    ("inferyardd-v*-linux-amd64", re.compile(r"^inferyardd-v(\d+\.\d+\.\d+)-linux-amd64$")),
    ("inferyardd-v*-linux-arm64", re.compile(r"^inferyardd-v(\d+\.\d+\.\d+)-linux-arm64$")),
    (
        "inferyardd-v*-windows-amd64.exe",
        re.compile(r"^inferyardd-v(\d+\.\d+\.\d+)-windows-amd64\.exe$"),
    ),
)

_REQUIRED_INFERYARD_PATTERNS: tuple[tuple[str, re.Pattern[str]], ...] = (
    ("inferyard-v*-darwin-arm64", re.compile(r"^inferyard-v(\d+\.\d+\.\d+)-darwin-arm64$")),
    ("inferyard-v*-darwin-amd64", re.compile(r"^inferyard-v(\d+\.\d+\.\d+)-darwin-amd64$")),
    ("inferyard-v*-linux-amd64", re.compile(r"^inferyard-v(\d+\.\d+\.\d+)-linux-amd64$")),
    ("inferyard-v*-linux-arm64", re.compile(r"^inferyard-v(\d+\.\d+\.\d+)-linux-arm64$")),
    (
        "inferyard-v*-windows-amd64.exe",
        re.compile(r"^inferyard-v(\d+\.\d+\.\d+)-windows-amd64\.exe$"),
    ),
)


def _validate_go_binary_assets(
    names: list[str],
    kind: str,
    patterns: tuple[tuple[str, re.Pattern[str]], ...],
) -> str:
    missing: list[str] = []
    versions: set[str] = set()
    for label, pattern in patterns:
        matches = [m for name in names if (m := pattern.fullmatch(name)) is not None]
        if not matches:
            missing.append(label)
        elif len(matches) > 1:
            raise SystemExit(f"duplicate {kind} release assets matching {label}: {names}")
        else:
            versions.add(matches[0].group(1))
    if missing:
        raise SystemExit(
            f"missing required {kind} release assets: {', '.join(missing)} (got {names})"
        )
    if len(versions) != 1:
        raise SystemExit(f"mismatched {kind} release versions: {sorted(versions)}")
    return next(iter(versions))


def generate_sha256sums(assets_dir: Path, *, expected_count: int = 15) -> Path:
    files = sorted(p for p in assets_dir.iterdir() if p.is_file() and p.name != "SHA256SUMS")
    names = [p.name for p in files]
    inferyardd_version = _validate_go_binary_assets(
        names, "inferyardd", _REQUIRED_INFERYARDD_PATTERNS
    )
    inferyard_version = _validate_go_binary_assets(
        names, "inferyard", _REQUIRED_INFERYARD_PATTERNS
    )
    if inferyardd_version != inferyard_version:
        raise SystemExit(
            "mismatched Go binary release versions: "
            f"inferyardd={inferyardd_version} inferyard={inferyard_version}"
        )
    if len(files) != expected_count:
        raise SystemExit(f"expected {expected_count} release assets, got {names}")
    lines = [f"{hashlib.sha256(p.read_bytes()).hexdigest()}  {p.name}\n" for p in files]
    out = assets_dir / "SHA256SUMS"
    out.write_text("".join(lines), encoding="utf-8")
    return out


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd", required=True)
    sub.add_parser("validate-version")
    sub.add_parser("select-darwin-runner")
    sub.add_parser("verify-cli-smoke")
    sub.add_parser("verify-dmg-entries")
    sha_p = sub.add_parser("generate-sha256sums")
    sha_p.add_argument("assets_dir", type=Path, default=Path("release-assets"), nargs="?")
    args = parser.parse_args(argv)

    if args.cmd == "validate-version":
        outputs = validate_version(
            Path.cwd(),
            event_name=os.environ.get("EVENT_NAME", ""),
            ref=os.environ.get("REF", ""),
            ref_type=os.environ.get("REF_TYPE", ""),
            ref_name=os.environ.get("REF_NAME", ""),
        )
        _write_github_output(outputs)
        return 0
    if args.cmd == "select-darwin-runner":
        outputs, reason = select_darwin_runner(
            token=os.environ.get("RUNNER_STATUS_TOKEN", ""),
            repo=os.environ.get("REPOSITORY", ""),
            self_hosted_var=os.environ.get("MACOS_SELF_HOSTED_RUNNER", ""),
        )
        print(f"Selected darwin-arm64 runner: {outputs['runner_json']} ({reason})")
        _write_github_output(outputs)
        return 0
    if args.cmd == "verify-cli-smoke":
        verify_cli_smoke(Path(os.environ["RUNNER_TEMP"]), os.environ["EXPECTED_VERSION"])
        return 0
    if args.cmd == "verify-dmg-entries":
        verify_dmg_entries(Path(os.environ["MOUNT_POINT"]))
        return 0
    if args.cmd == "generate-sha256sums":
        generate_sha256sums(args.assets_dir)
        return 0
    return 1


if __name__ == "__main__":
    raise SystemExit(main())

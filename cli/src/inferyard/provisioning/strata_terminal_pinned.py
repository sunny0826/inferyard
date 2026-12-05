"""Pinned official Strata Terminal archives per platform (mirrored by the Studio catalog)."""

from __future__ import annotations

import re

from inferyard.provisioning.polystrata_preflight_checks import GIB

STRATA_PINNED_RELEASE = "v0.2.26"
STRATA_PINNED_FEED = f"https://github.com/Niko1221/Strata/releases/download/{STRATA_PINNED_RELEASE}"
STRATA_RUNTIME_RECEIPT_DEFINITION = "strata-runtime.v1"
MIN_DISK_HEADROOM = 2 * GIB

STRATA_TERMINAL_ARCHIVES: dict[str, dict] = {
    "darwin/arm64": {
        "filename": "strata-control-0.1.74-macos-arm64.tar.gz",
        "sha256": "2af3bf02d75b07cbc6f9ec0cea8fac41ffafb486ee0f50b91d7567affb8b1bc9",
        "bytes": 43619808,
    },
    "linux/amd64": {
        "filename": "strata-control-0.1.74.1-linux-x86_64.tar.gz",
        "sha256": "62de4006570bc270df2aae22432e78506812d99f9cfd2062d8d7d6798b12f7bd",
        "bytes": 96458643,
    },
    "windows/amd64": {
        "filename": "strata-control-0.1.74.1-windows-x86_64.zip",
        "sha256": "ffc4848e65bacccc64487c9a1e0db330e5406edf2dfc8371828b916585f8cc68",
        "bytes": 63424306,
    },
}

# (feed platform, backend) for the q4_lite engine component that Qwen4 launch configs reference.
STRATA_SHAPE_ENGINE_TARGETS: dict[str, tuple[str, str]] = {
    "darwin/arm64": ("macos-arm64", "metal"),
    "linux/amd64": ("linux-x86_64", "cuda"),
    "windows/amd64": ("windows-x86_64", "cuda"),
}


def select_shape_engine_package(feed: dict, platform_key: str) -> dict | None:
    """Pick the q4_lite engine package for a platform; CUDA defaults to the cuda13 build."""
    target = STRATA_SHAPE_ENGINE_TARGETS.get(platform_key)
    if target is None:
        return None
    feed_platform, backend = target
    packages = feed.get("shape_engines", {}).get("packages", [])
    matches = [
        p for p in packages
        if isinstance(p, dict) and p.get("shape") == "q4_lite"
        and p.get("platform") == feed_platform and p.get("backend") == backend
    ]
    if not matches:
        return None
    preferred = [p for p in matches if "-cuda-cuda13" in str(p.get("url", ""))]
    return (preferred or matches)[0]


def default_strata_terminal(platform_key: str) -> tuple[str, dict] | None:
    """Return (URL, spec) for the pinned official Terminal archive on a platform."""
    spec = STRATA_TERMINAL_ARCHIVES.get(platform_key)
    if spec is None:
        return None
    return f"{STRATA_PINNED_FEED}/{spec['filename']}", dict(spec)


def parse_terminal_version(filename: str) -> str | None:
    match = re.match(r"^strata-control-(\d+(?:\.\d+)+)-[a-z0-9_-]+\.(?:tar\.gz|zip)$", filename.lower())
    return match.group(1) if match else None

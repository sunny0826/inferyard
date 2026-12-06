"""Packaged community resources, pinned archive trust roots, and installed profile validation."""

import re
from importlib.resources import files
from pathlib import PurePosixPath

from inferyard.contracts.validation import strict_json_loads
from inferyard.errors import ContractError
from inferyard.provisioning.preparation_io import PreparationError, sha256
from inferyard.provisioning.runtime_archive import safe_member

RELEASE = "prism-b10743-adfffbe"
BASE_URL = f"https://github.com/PrismML-Eng/llama.cpp/releases/download/{RELEASE}/"
VERSION_PATTERN = r"\b10743\b.*\badfffbe(?:41)?\b"
_PRISM_RELEASE_RE = re.compile(r"\b(prism-b\d+-[0-9a-f]{7,40})\b")
_UPSTREAM_VERSION_RE = re.compile(r"\bversion:\s*(\d+)\s*\(([0-9a-f]{7,40})\)")
_BUILD_COMMIT_RE = re.compile(r"\(\s*build\s+(\d+)\s*,\s*commit\s+([0-9a-f]{7,40})\s*\)")
_BUILD_TAG_RE = re.compile(r"\b(b\d+-[0-9a-f]{7,40})\b")
LLAMA_SERVER_VERSION_PATTERN = (
    rf"(?:{VERSION_PATTERN}|\bprism-b\d+-[0-9a-f]{{7,40}}\b"
    r"|\bversion:\s*\d+\s*\([0-9a-f]{7,40}\)"
    r"|\(\s*build\s+\d+\s*,\s*commit\s+[0-9a-f]{7,40}\s*\)|\bb\d+-[0-9a-f]{7,40}\b)"
)
ARCHIVES = {
    "cpu": (f"llama-{RELEASE}-bin-win-cpu-x64.zip", 19441568, "d0b3016c9cc4bc1385de68be034adee570277ba952dd94292ba3888b7f18cc44"),
    "cuda": (f"llama-{RELEASE}-bin-win-cuda-12.4-x64.zip", 257322810, "1b849f713bee42fda258de83770cd422e8f48dd631ce370eb0641f6458c69d87"),
    "runtime": ("cudart-llama-bin-win-cuda-12.4-x64.zip", 391443627, "8c79a9b226de4b3cacfd1f83d24f962d0773be79f1e7b75c6af4ded7e32ae1d6"),
}
PROFILES = {f"{RELEASE}-win-cpu-x64": "cpu", f"{RELEASE}-win-cuda-12.4-x64": "cuda"}


def resource_bytes(name):
    if not isinstance(name, str) or not name or "\\" in name or "\x00" in name:
        raise PreparationError("package_resource_invalid", 4)
    rel = PurePosixPath(name)
    if rel.is_absolute() or not rel.parts or any(p in ("", ".", "..") or ":" in p for p in rel.parts) or rel.as_posix() != name:
        raise PreparationError("package_resource_invalid", 4)
    if len(rel.parts) == 2 and rel.parts[0] == "bundles" and rel.parts[1].endswith(".json"):
        from inferyard.bundles.registry import bundle_bytes

        return bundle_bytes(rel.parts[1].removesuffix(".json"))
    try:
        return files("inferyard").joinpath("data/community", *rel.parts).read_bytes()
    except (OSError, ValueError):
        raise PreparationError("package_resource_invalid", 4) from None


def resolve_llama_server_release(version: dict) -> str:
    if re.search(VERSION_PATTERN, f"{version.get('stdout', '')}{version.get('stderr', '')}"):
        return RELEASE
    text = f"{version.get('stdout', '')}\n{version.get('stderr', '')}"
    for pattern, fmt in (
        (_PRISM_RELEASE_RE, lambda m: m.group(1)),
        (_UPSTREAM_VERSION_RE, lambda m: f"b{m.group(1)}-{m.group(2)}"),
        (_BUILD_COMMIT_RE, lambda m: f"b{m.group(1)}-{m.group(2)}"),
        (_BUILD_TAG_RE, lambda m: m.group(1)),
    ):
        if match := pattern.search(text):
            return fmt(match)
    raise PreparationError("unsupported_engine_build_requires_adapter_validation")


def profile_header(name):
    if name not in PROFILES:
        raise PreparationError("unsupported_runtime_profile")
    mode = PROFILES[name]
    archives = [
        dict(role=role, name=fn, source_url=BASE_URL + fn, bytes=sz, sha256=dg)
        for key, role in [(mode, "engine"), *([("runtime", "runtime")] if mode == "cuda" else [])]
        for fn, sz, dg in (ARCHIVES[key],)
    ]
    return dict(
        kind="community_runtime_profile.v1", schema_version=3, profile=name,
        platform="Windows", architecture="x64", mode=mode, engine_release=RELEASE,
        archives=archives, version_pattern=VERSION_PATTERN, version_timeout_seconds=10,
    )


def digest_string(value):
    return type(value) is str and re.fullmatch(r"[0-9a-f]{64}", value) is not None


def output_files(members):
    """Derive the final tree from trusted archive members, including flattened CUDA DLL copies."""
    servers = [m for m in members if m["role"] == "engine" and PurePosixPath(m["path"]).name == "llama-server.exe"]
    if len(servers) != 1:
        raise PreparationError("runtime_asset_mismatch")
    server = "engine/" + servers[0]["path"]
    parent, result, folded = PurePosixPath(server).parent, {}, {}
    for member in members:
        destination = member["role"] + "/" + member["path"]
        targets = [destination]
        if member["role"] == "runtime" and PurePosixPath(member["path"]).suffix.lower() == ".dll":
            targets.append(str(parent / PurePosixPath(member["path"]).name))
        for target in targets:
            old = folded.setdefault(target.casefold(), target)
            if old != target or (target in result and (result[target]["sha256"], result[target]["bytes"]) != (member["sha256"], member["bytes"])):
                raise PreparationError("runtime_library_collision")
            result[target] = member
    libraries = {
        PurePosixPath(path).name: member["sha256"]
        for path, member in sorted(result.items())
        if PurePosixPath(path).parent == parent and (path == server or path.lower().endswith(".dll"))
    }
    return server, str(parent / "engine-sha256.json"), libraries, result


def exact_value(value, expected):
    if type(value) is not type(expected):
        return False
    if type(expected) is dict:
        return set(value) == set(expected) and all(exact_value(value[k], v) for k, v in expected.items())
    if type(expected) is list:
        return len(value) == len(expected) and all(exact_value(a, b) for a, b in zip(value, expected, strict=True))
    return value == expected


def validate_profile(profile, name):
    header = profile_header(name)
    if type(profile) is not dict or set(profile) != set(header) | {"members", "engine_binary", "runtime_library_manifest", "libraries"}:
        raise ValueError
    if any(not exact_value(profile[k], v) for k, v in header.items()):
        raise ValueError
    members = profile["members"]
    if type(members) is not list or not members:
        raise ValueError
    roles, seen = {a["role"] for a in header["archives"]}, set()
    for member in members:
        if (
            type(member) is not dict or set(member) != {"role", "path", "bytes", "sha256"}
            or type(member["path"]) is not str or member["role"] not in roles
        ):
            raise ValueError
        safe_member(member["path"])
        if type(member["bytes"]) is not int or member["bytes"] < 0 or not digest_string(member["sha256"]):
            raise ValueError
        if (identity := (member["role"], member["path"].casefold())) in seen:
            raise ValueError
        seen.add(identity)
    if {m["role"] for m in members} != roles:
        raise ValueError
    server, manifest, libraries, _ = output_files(members)
    if (profile["engine_binary"], profile["runtime_library_manifest"], profile["libraries"]) != (server, manifest, libraries):
        raise ValueError
    return profile


def load_profile(name):
    profile_header(name)
    raw = resource_bytes(f"profile/{name}.json")
    try:
        profile = validate_profile(strict_json_loads(raw.decode()), name)
    except ValueError, TypeError, KeyError, ContractError, PreparationError:
        raise PreparationError("package_resource_invalid", 4) from None
    return profile, sha256(raw)

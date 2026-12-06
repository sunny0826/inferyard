"""Formal Windows lab binding: native stamps, single-file asset inspection, and process checks."""

import os
import struct
import time
from dataclasses import dataclass
from pathlib import Path

import psutil

from inferyard._io import sha256_bytes
from inferyard.contracts.validation import json_bytes, strict_json_loads
from inferyard.errors import ContractError, PreflightError
from inferyard.platforms.startup_arguments import argument_values, sanitized_arguments
from inferyard.platforms.windows_lab_api import (
    current_windows_lab_api, manifest_hash_seconds, verify_file_manifest,
)
from inferyard.platforms.windows_lab_process import (
    argv_digest, cwd_digest, verify_process_binding, windows_file_ancestors,
)

MAX_DIRECTORY_BYTES = 16 * 1024**2
_REQUIRED_KEYS = frozenset({"components", "objects", "bindings", "uses", "files"})
_ALLOWED_KEYS = _REQUIRED_KEYS | {"metadata", "provenance"}


def inspect_asset(config):
    model = config["model"]
    try:
        if model["kind"] == "gguf":
            from inferyard.platforms.gguf_metadata import read_metadata

            metadata = read_metadata(model["local_path"], extra_keys=("split.count",))
            if metadata.get("split.count", 1) != 1:
                raise PreflightError("lab_split_model_unsupported")
            return {"kind": "gguf", "source": "GGUF:metadata", "metadata": metadata}
        with Path(model["local_path"]).open("rb") as stream:
            header = stream.read(32)
            if len(header) != 32 or header[:8] != b"NINFER\0\x03":
                raise PreflightError("lab_native_container_header_invalid")
            length = struct.unpack("<Q", header[8:16])[0]
            if not 0 < length <= MAX_DIRECTORY_BYTES:
                raise PreflightError("lab_native_directory_bounds")
            directory = strict_json_loads(stream.read(length).decode("utf-8"))
            size = os.fstat(stream.fileno()).st_size
        return inspect_native(directory, header[16:].hex(), length, size, model)
    except (OSError, ValueError, UnicodeError, ContractError, KeyError, TypeError) as exc:
        raise PreflightError("lab_asset_invalid") from exc


def inspect_native(directory, artifact_id, length, size, model):
    if type(directory) is not dict or not _REQUIRED_KEYS <= directory.keys() <= _ALLOWED_KEYS:
        raise PreflightError("lab_native_directory_invalid")
    components, files = directory["components"], directory["files"]
    if (
        type(components) is not dict or "text" not in components
        or any(type(v) is not dict or type(v.get("config")) is not dict for v in components.values())
    ):
        raise PreflightError("lab_native_components_invalid")
    if type(files) is not list or len(files) != 1:
        raise PreflightError("lab_split_model_unsupported")
    entry = files[0]
    if (
        type(entry) is not dict or set(entry) != {"path", "payload_bytes"}
        or entry["path"] is not None or type(entry["payload_bytes"]) is not int
        or not 0 < entry["payload_bytes"] < 2**64
    ):
        raise PreflightError("lab_native_directory_invalid")
    if size != ((32 + length + 4095) // 4096 * 4096) + entry["payload_bytes"] or size != model["bytes"]:
        raise PreflightError("lab_native_directory_bounds")
    objects = directory["objects"]
    if type(objects) is not list or not objects or len(objects) > 100_000:
        raise PreflightError("lab_native_objects_invalid")
    previous_end, ids = 0, set()
    for obj in objects:
        if type(obj) is not dict:
            raise PreflightError("lab_native_objects_invalid")
        offset, count, identifier = obj.get("offset"), obj.get("bytes"), obj.get("id")
        if (
            type(offset) is not int or type(count) is not int or count <= 0
            or offset < previous_end or offset + count > entry["payload_bytes"]
            or type(identifier) is not str or not identifier or identifier in ids
        ):
            raise PreflightError("lab_native_objects_invalid")
        previous_end = offset + count
        ids.add(identifier)
    if type(directory["bindings"]) is not dict or type(directory["uses"]) is not list:
        raise PreflightError("lab_native_directory_invalid")
    with Path(model["component_ledger_path"]).open("rb") as stream:
        raw = stream.read(MAX_DIRECTORY_BYTES + 1)
    if len(raw) > MAX_DIRECTORY_BYTES:
        raise PreflightError("lab_component_ledger_invalid")
    ledger = strict_json_loads(raw.decode("utf-8"))
    expected = {
        "artifact_id": artifact_id, "model_sha256": model["sha256"],
        "components_sha256": sha256_bytes(json_bytes(components)),
    }
    if ledger != expected:
        raise PreflightError("lab_component_ledger_mismatch")
    return {
        "kind": "ninfer", "version": 3, "artifact_id": artifact_id,
        "components": sorted(components), "component_ledger": ledger, "source": "NINFER:v3:single_file",
    }


@dataclass(frozen=True)
class LabFileIdentity:
    path: str
    sha256: str
    size: int
    device: int
    inode: int
    mtime_ns: int
    native_stamp: list
    role: str

    def unchanged(self):
        try:
            api = current_windows_lab_api()
            for path in windows_file_ancestors(self.path):
                api.reject_reparse(path)
            volume, identifier, *rest = api.path_stamp(self.path)
            return [volume, identifier.hex(), *rest] == self.native_stamp
        except OSError, PreflightError:
            return False


def bind_files(config, library_manifest):
    """Bind declared lab assets; the caller passes the already-read library manifest."""
    entries = config["engine"]["asset_manifest"]
    verified = verify_file_manifest(entries, deadline=time.monotonic() + manifest_hash_seconds(entries))
    order = {"model": 0, "engine": 1, "template": 2, "component_ledger": 3, "library": 4}
    verified.sort(key=lambda row: order[row["role"]])
    files = [
        LabFileIdentity(
            row["path"], row["sha256"], row["bytes"], row["native_stamp"][0],
            int(row["native_stamp"][1], 16), row["native_stamp"][5] * 100, row["native_stamp"], row["role"],
        )
        for row in verified
    ]
    if library_manifest != {Path(r["path"]).name: r["sha256"] for r in entries if r["role"] == "library"}:
        raise PreflightError("lab_library_manifest_mismatch")
    inspect_asset(config)
    if not all(file.unchanged() for file in files):
        raise PreflightError("identity_file_changed")
    return files


def verify_process(config, model, engine, address, port):
    endpoint, settings = config["endpoint"], config["engine"]
    expected = {
        "pid": endpoint["server_pid"],
        "creation_filetime": endpoint["process_start_ticks"],
        "origin": f"{'https' if endpoint['url'].startswith('https:') else 'http'}://"
        f"{'[' + address + ']' if ':' in address else address}:{port}",
        "executable_path": engine.path,
        "executable_sha256": engine.sha256,
        "argv_sha256": argv_digest([engine.path, *settings["startup_args"]]),
        "cwd_sha256": cwd_digest(settings["working_directory"]),
    }
    first = verify_process_binding(
        expected, deadline=time.monotonic() + 5, bound_executable=engine,
        inspect_details=lambda: _process_details(config, model),
    )
    args = first.pop("details")
    return {
        **first, "pid": endpoint["server_pid"], "start_ticks": endpoint["process_start_ticks"],
        "binary": "verified", "model_mapping": "not_observed",
        "model_binding": "verified_startup_native_file_identity", "endpoint": "verified",
        "startup_args": sanitized_arguments(args),
        "engine_environment": "verified_cuda_device_cache_overrides",
    }


def _process_details(config, model):
    endpoint, settings = config["endpoint"], config["engine"]
    try:
        args = psutil.Process(endpoint["server_pid"]).cmdline()[1:]
        if sanitized_arguments(args) != settings["startup_args"]:
            raise PreflightError("service_startup_arguments_mismatch")
        models = [v for _, _, v in argument_values(args, ("-m", "--model")) if v is not None]
        if settings["adapter"] == "ninfer" and args and not args[0].startswith("-"):
            models.insert(0, args[0])
        if len(models) != 1:
            raise PreflightError("service_model_mapping_unverified")
        candidate = Path(models[0])
        if not candidate.is_absolute():
            candidate = Path(settings["working_directory"]) / candidate
        stamp = current_windows_lab_api().path_stamp(str(candidate))
        if (stamp[0], int.from_bytes(stamp[1], "big")) != (model.device, model.inode) or not model.unchanged():
            raise PreflightError("service_model_argument_mismatch")
    except (OSError, psutil.Error) as exc:
        raise PreflightError("lab_windows_identity_incomplete") from exc
    return args

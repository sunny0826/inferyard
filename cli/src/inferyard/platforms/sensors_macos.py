"""Read-only AppleSMC RPC and identity-bound SMC temperature sensor collection."""

from __future__ import annotations

import ctypes as c
import json
import math
import os
import stat
import struct
import sys
import time
import uuid
import weakref
from contextlib import suppress
from copy import deepcopy
from pathlib import Path

from inferyard.platforms.environment_constants import sensor_sample
from inferyard.platforms.macos_native import bind_signatures, boot_id, cached_sysctl_int
from inferyard.platforms.platform_io import open_nofollow

_INVENTORY_CACHE: dict[tuple[int, int], tuple[list[dict], list[dict]]] = {}
_LIMITATIONS = [
    "private_smc_abi", "sensor_key_not_core_identity", "no_cross_sensor_aggregation",
    "no_throttling_inference", "frequency_energy_not_collected",
]


class SMCError(ValueError):
    pass


class KeyInfo(c.Structure):
    _fields_ = [("size", c.c_uint32), ("kind", c.c_uint32), ("attributes", c.c_uint8)]


class Version(c.Structure):
    _fields_ = [("major", c.c_uint8), ("minor", c.c_uint8), ("build", c.c_uint8), ("reserved", c.c_uint8), ("release", c.c_uint16)]


class Limits(c.Structure):
    _fields_ = [("version", c.c_uint16), ("length", c.c_uint16), ("cpu", c.c_uint32), ("gpu", c.c_uint32), ("memory", c.c_uint32)]


class KeyData(c.Structure):
    _fields_ = [
        ("key", c.c_uint32), ("version", Version), ("limits", Limits), ("info", KeyInfo),
        ("result", c.c_uint8), ("status", c.c_uint8), ("command", c.c_uint8),
        ("index", c.c_uint32), ("data", c.c_uint8 * 32),
    ]


class SMC:
    _SHARED_INFO_CACHE: dict[tuple[int, str], dict] = {}

    def __init__(self):
        if sys.platform != "darwin" or c.sizeof(KeyData) != 80:
            raise SMCError("smc_native_abi_unavailable")
        io = bind_signatures(
            c.CDLL("/System/Library/Frameworks/IOKit.framework/IOKit"),
            {
                "IOServiceMatching": ([c.c_char_p], c.c_void_p),
                "IOServiceGetMatchingService": ([c.c_uint32, c.c_void_p], c.c_uint32),
                "IOServiceOpen": ([c.c_uint32, c.c_uint32, c.c_uint32, c.POINTER(c.c_uint32)], c.c_int),
                "IOServiceClose": ([c.c_uint32], c.c_int),
                "IOObjectRelease": ([c.c_uint32], c.c_int),
                "IORegistryEntryGetRegistryEntryID": ([c.c_uint32, c.POINTER(c.c_uint64)], c.c_int),
                "IOConnectCallStructMethod": ([c.c_uint32, c.c_uint32, c.c_void_p, c.c_size_t, c.c_void_p, c.POINTER(c.c_size_t)], c.c_int),
            },
        )
        if not (service := io.IOServiceGetMatchingService(0, io.IOServiceMatching(b"AppleSMC"))):
            raise SMCError("smc_service_unavailable")
        connection = c.c_uint32()
        try:
            task = c.c_uint32.in_dll(c.CDLL(None), "mach_task_self_").value
            if io.IOServiceOpen(service, task, 0, c.byref(connection)) or not connection.value:
                raise SMCError("smc_connection_unavailable")
            self.io, self.service, self.connection = io, service, connection.value
            self.entry_id, self._info_cache = self.identity(), {}
        except BaseException:
            if connection.value:
                io.IOServiceClose(connection.value)
            io.IOObjectRelease(service)
            raise
        self.cleanup = weakref.finalize(self, self._close, io, self.connection, service)

    @staticmethod
    def _close(io, connection, service):
        io.IOServiceClose(connection)
        io.IOObjectRelease(service)

    def close(self):
        self.cleanup()

    def identity(self):
        value = c.c_uint64()
        if self.io.IORegistryEntryGetRegistryEntryID(self.service, c.byref(value)) or not value.value:
            raise SMCError("smc_identity_unavailable")
        return value.value

    def _assert_identity(self):
        if self.identity() != self.entry_id:
            raise SMCError("source_changed")

    def _rpc_unchecked(self, request):
        response, size = KeyData(), c.c_size_t(c.sizeof(KeyData))
        code = self.io.IOConnectCallStructMethod(self.connection, 2, c.byref(request), c.sizeof(request), c.byref(response), c.byref(size))
        if code or response.result or size.value != c.sizeof(KeyData):
            raise SMCError("smc_read_unavailable")
        return response

    @staticmethod
    def _key(key):
        if not isinstance(key, str) or len(key) != 4 or not key.isascii():
            raise SMCError("invalid_smc_key")
        return int.from_bytes(key.encode("ascii"), "big")

    def _info_unchecked(self, key):
        if (cached := self._info_cache.get(key) or self._SHARED_INFO_CACHE.get((self.entry_id, key))) is not None:
            self._info_cache[key] = cached
            return dict(cached)
        info = self._rpc_unchecked(KeyData(key=self._key(key), command=9)).info
        result = {"size": info.size, "type": info.kind.to_bytes(4, "big").decode("ascii"), "attributes": info.attributes}
        self._info_cache[key] = result
        if len(self._SHARED_INFO_CACHE) < 4096:
            self._SHARED_INFO_CACHE[(self.entry_id, key)] = result
        return dict(result)

    def _read_unchecked(self, key):
        info = self._info_unchecked(key)
        if not 0 < info["size"] <= 32:
            raise SMCError("invalid_smc_payload_size")
        request = KeyData(key=self._key(key), command=5)
        request.info = KeyInfo(info["size"], self._key(info["type"]), info["attributes"])
        return info, bytes(self._rpc_unchecked(request).data[: info["size"]])

    def info(self, key):
        self._assert_identity()
        result = self._info_unchecked(key)
        self._assert_identity()
        return result

    def read(self, key):
        self._assert_identity()
        result = self._read_unchecked(key)
        self._assert_identity()
        return result

    def keys(self, *, limit=4096):
        self._assert_identity()
        info, raw = self._read_unchecked("#KEY")
        if info["size"] != 4 or info["type"] != "ui32":
            raise SMCError("smc_key_inventory_invalid")
        if not 0 < (count := int.from_bytes(raw, "big")) <= limit:
            raise SMCError("smc_key_inventory_limit")
        keys = [self._rpc_unchecked(KeyData(command=8, index=i)).key.to_bytes(4, "big").decode("ascii") for i in range(count)]
        self._assert_identity()
        if len(set(keys)) != count:
            raise SMCError("smc_key_inventory_duplicate")
        return keys


def warm_sensors() -> None:
    MacSensors()


def _smc_cache_path() -> Path | None:
    return Path(f"/var/tmp/inferyard-smc-keys.{os.getuid()}.json") if hasattr(os, "getuid") else None


def _boot_signature() -> str | int | None:
    return boot_id() or cached_sysctl_int("kern.boottime")


def _valid_temp_key(key: object) -> bool:
    return isinstance(key, str) and len(key) == 4 and key.isascii() and key.startswith(("Tp", "Tg"))


def _load_hint_keys(entry_id: int, limit: int, cache_path: Path | None = None) -> tuple[list[str], list[str]] | None:
    path, sig = cache_path or _smc_cache_path(), _boot_signature()
    if path is None or sig is None:
        return None
    try:
        fd = open_nofollow(path, os.O_RDONLY)
    except OSError:
        return None
    try:
        with os.fdopen(fd, "rb") as stream:
            st = os.fstat(stream.fileno())
            if (
                not stat.S_ISREG(st.st_mode) or st.st_nlink != 1 or st.st_uid != os.getuid()
                or stat.S_IMODE(st.st_mode) != 0o600 or not 0 < st.st_size <= 65536
            ):
                return None
            doc = json.loads(stream.read(65536).decode("utf-8"))
    except (OSError, UnicodeError, ValueError, TypeError):
        return None
    if not isinstance(doc, dict) or doc.get("schema") != 1 or doc.get("boot_id") != sig or doc.get("entry_id") != entry_id:
        return None
    keys, issue_keys = doc.get("keys"), doc.get("issue_keys", [])
    if (
        not isinstance(keys, list) or not isinstance(issue_keys, list)
        or not 0 < len(keys) + len(issue_keys) <= limit
        or not all(_valid_temp_key(k) for k in (*keys, *issue_keys))
        or len(set(keys) | set(issue_keys)) != len(keys) + len(issue_keys)
    ):
        return None
    return sorted(keys), sorted(issue_keys)


def _save_hint_keys(entry_id: int, keys: list[str], issue_keys: list[str], cache_path: Path | None = None) -> None:
    path, sig = cache_path or _smc_cache_path(), _boot_signature()
    if path is None or sig is None:
        return
    tmp = path.parent / f".{path.name}.{os.getpid()}.{uuid.uuid4().hex}.tmp"
    payload = json.dumps({"schema": 1, "boot_id": sig, "entry_id": entry_id, "keys": keys, "issue_keys": issue_keys}, separators=(",", ":")).encode("utf-8")
    try:
        with os.fdopen(open_nofollow(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "wb") as stream:
            stream.write(payload)
        os.replace(tmp, path)
    except OSError:
        with suppress(OSError):
            tmp.unlink(missing_ok=True)


def _build_source(entry_id: int, key: str, info: dict) -> dict:
    return {
        "source": "AppleSMC:" + key, "metric_name": "temperature", "unit": "celsius",
        "scale": 1, "semantics": "smc_key_reported",
        "identity": {"registry_entry_id": entry_id, "key": key, **info},
    }


def _is_float32_info(info: dict) -> bool:
    return info["type"] == "flt " and info["size"] == 4


def _verify_hint_inventory(client: SMC, keys: list[str], issue_keys: list[str]) -> tuple[list[dict], list[dict]] | None:
    try:
        if client.identity() != client.entry_id:
            return None
        issue_set, sources, issues = set(issue_keys), [], []
        for key in sorted((*keys, *issue_keys)):
            info = client._info_unchecked(key)
            is_flt = _is_float32_info(info)
            if (key in issue_set) == is_flt:
                return None
            if is_flt:
                sources.append(_build_source(client.entry_id, key, info))
            else:
                issues.append({"key": key, "reason": "smc_temperature_encoding_unknown"})
        return (sources, issues) if client.identity() == client.entry_id and len(sources) == len(keys) else None
    except (OSError, ValueError, AttributeError):
        return None


class MacSensors:
    def __init__(self, *, factory=SMC, clock=time.monotonic_ns, limit=128, cache_path=None):
        self.clock, self.sources, self.issues, self.lost, self.client = clock, [], [], set(), None
        use_cache = factory is SMC
        try:
            self.client = factory()
            cache_key = (self.client.entry_id, limit)
            if use_cache and cache_path is None and cache_key in _INVENTORY_CACHE:
                if self.client.identity() != self.client.entry_id:
                    raise SMCError("source_changed")
                cached_sources, cached_issues = _INVENTORY_CACHE[cache_key]
                for src in cached_sources:
                    ident = src["identity"]
                    self.client._info_cache[ident["key"]] = {k: ident[k] for k in ("size", "type", "attributes")}
                self.sources, self.issues = deepcopy(cached_sources), deepcopy(cached_issues)
                return
            if use_cache and (hint := _load_hint_keys(self.client.entry_id, limit, cache_path=cache_path)):
                if (verified := _verify_hint_inventory(self.client, hint[0], hint[1])) is not None:
                    self.sources, self.issues = verified
                    if cache_path is None:
                        _INVENTORY_CACHE[cache_key] = (deepcopy(self.sources), deepcopy(self.issues))
                    return
            keys = sorted(k for k in self.client.keys() if k.startswith(("Tp", "Tg")))
            if not keys or len(keys) > limit:
                raise SMCError("smc_temperature_inventory_unavailable")
            valid_keys, bad_keys = [], []
            info_fn = self.client._info_unchecked if use_cache and hasattr(self.client, "_info_unchecked") else self.client.info
            for key in keys:
                info = info_fn(key)
                if not _is_float32_info(info):
                    self.issues.append({"key": key, "reason": "smc_temperature_encoding_unknown"})
                    bad_keys.append(key)
                else:
                    valid_keys.append(key)
                    self.sources.append(_build_source(self.client.entry_id, key, info))
            if use_cache:
                if self.client.identity() != self.client.entry_id:
                    raise SMCError("source_changed")
                if cache_path is None:
                    _INVENTORY_CACHE[cache_key] = (deepcopy(self.sources), deepcopy(self.issues))
                _save_hint_keys(self.client.entry_id, valid_keys, bad_keys, cache_path=cache_path)
        except (OSError, ValueError, AttributeError) as exc:
            self.sources = []
            self.issues.append({"reason": str(exc) if isinstance(exc, SMCError) else "smc_source_unavailable"})

    def metadata(self):
        return {
            "sources": self.sources, "discovery_issues": self.issues,
            "limitations": list(_LIMITATIONS),
            "missing_metrics": ["frequency", *([] if self.sources else ["temperature"])],
        }

    def collect(self, phase, request_id):
        samples, fast_client, batch_ok = [], isinstance(self.client, SMC), False
        if fast_client and self.sources:
            try:
                batch_ok = self.client.identity() == self.client.entry_id
            except (OSError, ValueError, AttributeError):
                batch_ok = False
        for source in self.sources:
            started, value, reason, key = self.clock(), None, None, source["identity"]["key"]
            try:
                if key in self.lost:
                    raise SMCError("source_changed")
                if fast_client:
                    if not batch_ok or self.client.entry_id != source["identity"]["registry_entry_id"]:
                        raise SMCError("source_changed")
                    info, raw = self.client._read_unchecked(key)
                else:
                    if self.client.identity() != source["identity"]["registry_entry_id"]:
                        raise SMCError("source_changed")
                    info, raw = self.client.read(key)
                if {"registry_entry_id": self.client.entry_id, "key": key, **info} != source["identity"]:
                    raise SMCError("source_changed")
                value = struct.unpack("<f", raw)[0]
                if not math.isfinite(value) or not -273.15 <= value <= 200:
                    raise SMCError("invalid_sensor_value")
            except (OSError, ValueError, struct.error, AttributeError) as exc:
                value = None
                reason = str(exc) if isinstance(exc, SMCError) else "smc_source_unavailable"
                if reason == "source_changed":
                    self.lost.add(key)
            samples.append(sensor_sample(
                "macos-smc.v1", phase, request_id, "temperature", source["source"],
                "celsius", "smc_key_reported", value, value, reason, started, self.clock(),
            ))
        if fast_client and batch_ok and self.sources:
            try:
                if self.client.identity() != self.client.entry_id:
                    raise SMCError("source_changed")
            except (OSError, ValueError, AttributeError):
                for idx, source in enumerate(self.sources):
                    self.lost.add(source["identity"]["key"])
                    samples[idx].update({"raw_value": None, "value": None, "missing_reason": "source_changed"})
        return samples

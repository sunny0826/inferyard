"""Identity-bound SMC temperature samples; unknown encodings remain missing."""

from __future__ import annotations

import json
import math
import os
import stat
import struct
import threading
import time
import uuid
from contextlib import contextmanager
from copy import deepcopy
from pathlib import Path

from inferyard.platforms.macos_native import boot_id, cached_sysctl_int
from inferyard.platforms.platform_io import open_nofollow
from inferyard.platforms.smc_macos import SMC, SMCError

_COALESCE_NS = 2_000_000_000
_REFRESHER_LEASE_NS = 30_000_000_000
_REFRESHER_INTERVAL_S = 0.6

_INVENTORY_CACHE: dict[tuple[int, int], tuple[list[dict], list[dict]]] = {}
_RECENT_READINGS: dict[tuple[int, tuple[str, ...]], tuple[int, list[float]]] = {}
_REFRESH_LOCK = threading.Lock()
_REFRESH_WAKE = threading.Event()
_REFRESH_ACTIVE = False
_REFRESH_TARGET: tuple[int, tuple[dict, ...]] | None = None
_LAST_DEMAND_NS = 0
_FOREGROUND_BUSY = 0


@contextmanager
def foreground_busy():
    global _FOREGROUND_BUSY
    with _REFRESH_LOCK:
        _FOREGROUND_BUSY += 1
    try:
        yield
    finally:
        with _REFRESH_LOCK:
            _FOREGROUND_BUSY = max(0, _FOREGROUND_BUSY - 1)


def notify_idle_after_request() -> None:
    with _REFRESH_LOCK:
        if _FOREGROUND_BUSY > 0 or _REFRESH_TARGET is None or not _REFRESH_ACTIVE:
            return
        entry_id, sources = _REFRESH_TARGET
    key_tuple = tuple(s["identity"]["key"] for s in sources)
    recent = _RECENT_READINGS.get((entry_id, key_tuple))
    if recent is None or time.monotonic_ns() - recent[0] >= 250_000_000:
        _REFRESH_WAKE.set()


def _read_batch_values(client: SMC, sources: tuple[dict, ...]) -> tuple[int, list[float]] | None:
    from inferyard.platforms.smc_macos import KeyData, KeyInfo

    if client.identity() != client.entry_id:
        return None
    values: list[float] = []
    for source in sources:
        ident = source["identity"]
        if client.entry_id != ident["registry_entry_id"]:
            return None
        key = ident["key"]
        info = client._info_cache.get(key) or client._info_unchecked(key)
        if not 0 < info["size"] <= 32 or {"registry_entry_id": client.entry_id, "key": key, **info} != ident:
            return None
        req = KeyData(key=client._key(key), command=5)
        req.info = KeyInfo(info["size"], client._key(info["type"]), info["attributes"])
        raw = bytes(client._rpc_unchecked(req).data[: info["size"]])
        val = struct.unpack("<f", raw)[0]
        if not math.isfinite(val) or not -273.15 <= val <= 200:
            return None
        values.append(val)
    finished_ns = time.monotonic_ns()
    if client.identity() != client.entry_id:
        return None
    return finished_ns, values


def _smc_refresh_worker() -> None:
    global _REFRESH_ACTIVE
    bg_client: SMC | None = None
    try:
        from inferyard.platforms.engine_fit_macos_listener import warm_listener_scan
        from inferyard.platforms.power_macos import refresh_native

        while True:
            _REFRESH_WAKE.wait(timeout=_REFRESHER_INTERVAL_S)
            _REFRESH_WAKE.clear()
            with _REFRESH_LOCK:
                if time.monotonic_ns() - _LAST_DEMAND_NS > _REFRESHER_LEASE_NS or _REFRESH_TARGET is None:
                    _REFRESH_ACTIVE = False
                    return
                if _FOREGROUND_BUSY > 0:
                    continue
                entry_id, sources = _REFRESH_TARGET
            try:
                if bg_client is None or bg_client.entry_id != entry_id:
                    bg_client = SMC()
                if bg_client.entry_id == entry_id:
                    res = _read_batch_values(bg_client, sources)
                    if res is not None:
                        key_tuple = tuple(s["identity"]["key"] for s in sources)
                        _RECENT_READINGS[(entry_id, key_tuple)] = res
                refresh_native()
                warm_listener_scan()
            except Exception:
                bg_client = None
    finally:
        with _REFRESH_LOCK:
            _REFRESH_ACTIVE = False


def _touch_refresher(entry_id: int, sources: list[dict]) -> None:
    global _LAST_DEMAND_NS, _REFRESH_ACTIVE, _REFRESH_TARGET
    if not sources:
        return
    now_ns = time.monotonic_ns()
    with _REFRESH_LOCK:
        _LAST_DEMAND_NS = now_ns
        _REFRESH_TARGET = (entry_id, tuple(sources))
        if not _REFRESH_ACTIVE:
            _REFRESH_ACTIVE = True
            threading.Thread(target=_smc_refresh_worker, name="inferyard-smc-refresh", daemon=True).start()


def warm_sensors() -> None:
    s = MacSensors()
    if s.sources:
        s.collect("warmup", None)
        _touch_refresher(s.client.entry_id, s.sources)


def _smc_cache_path() -> Path | None:
    if not hasattr(os, "getuid"):
        return None
    return Path(f"/var/tmp/inferyard-smc-keys.{os.getuid()}.json")


def _boot_signature() -> str | int | None:
    return boot_id() or cached_sysctl_int("kern.boottime")


def _valid_temp_key(key: object) -> bool:
    return (
        isinstance(key, str)
        and len(key) == 4
        and key.isascii()
        and key.startswith(("Tp", "Tg"))
    )


def _load_hint_keys(entry_id: int, limit: int, cache_path: Path | None = None) -> tuple[list[str], list[str]] | None:
    path = cache_path or _smc_cache_path()
    sig = _boot_signature()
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
                not stat.S_ISREG(st.st_mode)
                or st.st_nlink != 1
                or st.st_uid != os.getuid()
                or stat.S_IMODE(st.st_mode) != 0o600
                or st.st_size <= 0
                or st.st_size > 65536
            ):
                return None
            doc = json.loads(stream.read(65536).decode("utf-8"))
    except (OSError, UnicodeError, ValueError, TypeError):
        return None
    if not isinstance(doc, dict) or doc.get("schema") != 1:
        return None
    if doc.get("boot_id") != sig or doc.get("entry_id") != entry_id:
        return None
    keys = doc.get("keys")
    issue_keys = doc.get("issue_keys", [])
    if (
        not isinstance(keys, list)
        or not isinstance(issue_keys, list)
        or not 0 < len(keys) + len(issue_keys) <= limit
        or not all(_valid_temp_key(k) for k in keys)
        or not all(_valid_temp_key(k) for k in issue_keys)
    ):
        return None
    if len(set(keys) | set(issue_keys)) != len(keys) + len(issue_keys):
        return None
    return sorted(keys), sorted(issue_keys)


def _save_hint_keys(
    entry_id: int, keys: list[str], issue_keys: list[str], cache_path: Path | None = None
) -> None:
    path = cache_path or _smc_cache_path()
    sig = _boot_signature()
    if path is None or sig is None:
        return
    tmp = path.parent / f".{path.name}.{os.getpid()}.{uuid.uuid4().hex}.tmp"
    payload = json.dumps(
        {
            "schema": 1,
            "boot_id": sig,
            "entry_id": entry_id,
            "keys": keys,
            "issue_keys": issue_keys,
        },
        separators=(",", ":"),
    ).encode("utf-8")
    try:
        fd = open_nofollow(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(fd, "wb") as stream:
            stream.write(payload)
        os.replace(tmp, path)
    except OSError:
        try:
            tmp.unlink(missing_ok=True)
        except OSError:
            pass


def _build_source(entry_id: int, key: str, info: dict) -> dict:
    return {
        "source": "AppleSMC:" + key,
        "metric_name": "temperature",
        "unit": "celsius",
        "scale": 1,
        "semantics": "smc_key_reported",
        "identity": {"registry_entry_id": entry_id, "key": key, **info},
    }


def _verify_hint_inventory(
    client: SMC, keys: list[str], issue_keys: list[str]
) -> tuple[list[dict], list[dict]] | None:
    try:
        if client.identity() != client.entry_id:
            return None
        sources: list[dict] = []
        issues: list[dict] = []
        for key in sorted([*keys, *issue_keys]):
            info = client._info_unchecked(key)
            if key in issue_keys:
                if info["type"] == "flt " and info["size"] == 4:
                    return None
                issues.append({"key": key, "reason": "smc_temperature_encoding_unknown"})
            else:
                if info["type"] != "flt " or info["size"] != 4:
                    return None
                sources.append(_build_source(client.entry_id, key, info))
        if client.identity() != client.entry_id or len(sources) != len(keys):
            return None
        return sources, issues
    except (OSError, ValueError, AttributeError):
        return None


class MacSensors:
    def __init__(self, *, factory=SMC, clock=time.monotonic_ns, limit=128, cache_path=None):
        self.clock, self.sources, self.issues, self.lost = clock, [], [], set()
        self.client = None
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
                    self.client._info_cache[ident["key"]] = {
                        "size": ident["size"],
                        "type": ident["type"],
                        "attributes": ident["attributes"],
                    }
                self.sources = deepcopy(cached_sources)
                self.issues = deepcopy(cached_issues)
                return

            if use_cache:
                hint = _load_hint_keys(self.client.entry_id, limit, cache_path=cache_path)
                if hint is not None:
                    verified = _verify_hint_inventory(self.client, hint[0], hint[1])
                    if verified is not None:
                        self.sources, self.issues = verified
                        if cache_path is None:
                            _INVENTORY_CACHE[cache_key] = (
                                deepcopy(self.sources),
                                deepcopy(self.issues),
                            )
                        return

            keys = sorted(k for k in self.client.keys() if k.startswith(("Tp", "Tg")))
            if not keys or len(keys) > limit:
                raise SMCError("smc_temperature_inventory_unavailable")
            valid_keys: list[str] = []
            bad_keys: list[str] = []
            for key in keys:
                info = (
                    self.client._info_unchecked(key)
                    if use_cache and hasattr(self.client, "_info_unchecked")
                    else self.client.info(key)
                )
                if info["type"] != "flt " or info["size"] != 4:
                    self.issues.append({"key": key, "reason": "smc_temperature_encoding_unknown"})
                    bad_keys.append(key)
                    continue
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
            self.issues.append(
                {"reason": str(exc) if isinstance(exc, SMCError) else "smc_source_unavailable"}
            )

    def metadata(self):
        return {
            "sources": self.sources,
            "discovery_issues": self.issues,
            "limitations": [
                "private_smc_abi",
                "sensor_key_not_core_identity",
                "no_cross_sensor_aggregation",
                "no_throttling_inference",
                "frequency_energy_not_collected",
            ],
            "missing_metrics": ["frequency", *([] if self.sources else ["temperature"])],
        }

    def collect(self, phase, request_id):
        samples = []
        fast_client = isinstance(self.client, SMC)
        batch_ok = False
        if fast_client and self.sources:
            try:
                batch_ok = self.client.identity() == self.client.entry_id
            except (OSError, ValueError, AttributeError):
                batch_ok = False
        can_coalesce = (
            fast_client
            and batch_ok
            and self.sources
            and not self.lost
            and self.clock is time.monotonic_ns
        )
        coalesce_key = (
            (self.client.entry_id, tuple(s["identity"]["key"] for s in self.sources))
            if can_coalesce
            else None
        )
        if coalesce_key is not None:
            _touch_refresher(self.client.entry_id, self.sources)
            recent = _RECENT_READINGS.get(coalesce_key)
            now_ns = self.clock()
            if recent is not None and 0 <= now_ns - recent[0] <= _COALESCE_NS:
                return [
                    {
                        "collector": "macos-smc.v1",
                        "server_pid": None,
                        "process_start_ticks": None,
                        "phase": phase,
                        "request_id": request_id,
                        "metric_name": "temperature",
                        "source": src["source"],
                        "unit": "celsius",
                        "semantics": "smc_key_reported",
                        "raw_value": val,
                        "value": val,
                        "missing_reason": None,
                        "read_started_ns": now_ns,
                        "read_finished_ns": now_ns,
                    }
                    for src, val in zip(self.sources, recent[1], strict=True)
                ]
        for source in self.sources:
            started, value, reason = self.clock(), None, None
            key = source["identity"]["key"]
            try:
                if key in self.lost:
                    raise SMCError("source_changed")
                if fast_client:
                    if not batch_ok or self.client.entry_id != source["identity"]["registry_entry_id"]:
                        raise SMCError("source_changed")
                    info = self.client._info_unchecked(key)
                    if not 0 < info["size"] <= 32:
                        raise SMCError("invalid_smc_payload_size")
                    from inferyard.platforms.smc_macos import KeyData, KeyInfo

                    req = KeyData(key=self.client._key(key), command=5)
                    req.info = KeyInfo(
                        info["size"], self.client._key(info["type"]), info["attributes"]
                    )
                    raw = bytes(self.client._rpc_unchecked(req).data[: info["size"]])
                else:
                    if self.client.identity() != source["identity"]["registry_entry_id"]:
                        raise SMCError("source_changed")
                    info, raw = self.client.read(key)
                if {"registry_entry_id": self.client.entry_id, "key": key, **info} != source[
                    "identity"
                ]:
                    raise SMCError("source_changed")
                value = struct.unpack("<f", raw)[0]
                if not math.isfinite(value) or not -273.15 <= value <= 200:
                    raise SMCError("invalid_sensor_value")
            except (OSError, ValueError, struct.error, AttributeError) as exc:
                value = None
                reason = str(exc) if isinstance(exc, SMCError) else "smc_source_unavailable"
                if reason == "source_changed":
                    self.lost.add(key)
            samples.append(
                {
                    "collector": "macos-smc.v1",
                    "server_pid": None,
                    "process_start_ticks": None,
                    "phase": phase,
                    "request_id": request_id,
                    "metric_name": "temperature",
                    "source": source["source"],
                    "unit": "celsius",
                    "semantics": "smc_key_reported",
                    "raw_value": value,
                    "value": value,
                    "missing_reason": reason,
                    "read_started_ns": started,
                    "read_finished_ns": self.clock(),
                }
            )
        if fast_client and batch_ok and self.sources:
            try:
                if self.client.identity() != self.client.entry_id:
                    raise SMCError("source_changed")
                if (
                    coalesce_key is not None
                    and not self.lost
                    and all(s["missing_reason"] is None for s in samples)
                ):
                    _RECENT_READINGS[coalesce_key] = (
                        samples[-1]["read_finished_ns"],
                        [s["value"] for s in samples],
                    )
            except (OSError, ValueError, AttributeError):
                for idx, source in enumerate(self.sources):
                    self.lost.add(source["identity"]["key"])
                    samples[idx]["raw_value"] = None
                    samples[idx]["value"] = None
                    samples[idx]["missing_reason"] = "source_changed"
        return samples

"""Unified 5-tier hardware fit evaluator and spotlight recommender for local & remote hardware."""

from __future__ import annotations

from copy import deepcopy
from dataclasses import dataclass, replace
from typing import TYPE_CHECKING

from inferyard._io import parse_version as _parse_version
from inferyard.catalog.loader import _as_dict, _dict_items, artifact_urls
from inferyard.platforms.polystrata_accelerators import (
    MIN_MACOS_METAL,
    MIN_NVIDIA_COMPUTE,
    apple_metal_gpu_summary,
    valid_bytes,
)

if TYPE_CHECKING:
    from collections.abc import Callable

    from inferyard.contracts.json_digest import JSONRecord, JSONValue

GIB = 1 << 30
_VRAM_TOLERANCE = 512 * 1024**2
_FIT_RANK: dict[str, int] = {"optimal": 4, "fits": 3, "tight": 2, "hybrid": 2, "incompatible": 0}


def _str_items(value: JSONValue) -> list[str]:
    return [str(item) for item in value] if isinstance(value, list) else []


def _as_int(value: JSONValue, default: int = 0) -> int:
    return int(value) if isinstance(value, (int, float)) and not isinstance(value, bool) else default


def _as_float(value: JSONValue, default: float = 0.0) -> float:
    return float(value) if isinstance(value, (int, float)) and not isinstance(value, bool) else default


def _opt_int(value: JSONValue) -> int | None:
    return value if isinstance(value, int) and not isinstance(value, bool) else None


def _is_eligible_nvidia(dev: JSONRecord) -> bool:
    cap = _parse_version(dev.get("compute_capability"))
    return cap is None or (len(cap) >= 2 and (cap[0], cap[1]) >= MIN_NVIDIA_COMPUTE)


def _detect_apple_metal(
    hardware: JSONRecord,
    devices: list[JSONRecord],
    system: str,
    ram_total: int,
) -> tuple[str, int, str] | None:
    if system != "Darwin":
        return None
    metal_gpu = apple_metal_gpu_summary(hardware)
    if metal_gpu is None:
        metal_gpu = next(
            (
                dev for dev in devices
                if str(dev.get("vendor") or "").lower() == "apple" or dev.get("metal_supported") is True
            ),
            None,
        )
    os_ver = _parse_version(hardware.get("os_version"))
    if metal_gpu is None or (os_ver is not None and os_ver < MIN_MACOS_METAL):
        return None
    return "metal", int(ram_total * 0.75), str(metal_gpu.get("name") or "Apple Silicon")


def _detect_discrete_gpu(devices: list[JSONRecord]) -> tuple[str, int, str]:
    backend, vram_bytes, gpu_label = "cpu", 0, ""
    for dev in devices:
        vram = valid_bytes(dev.get("memory_total_bytes"))
        if not vram or vram <= vram_bytes:
            continue
        vendor = str(dev.get("vendor") or "").lower()
        if vendor == "nvidia" and _is_eligible_nvidia(dev):
            backend, vram_bytes, gpu_label = "cuda", vram, str(dev.get("name") or "NVIDIA GPU")
        elif vendor == "amd" and backend != "cuda":
            backend, vram_bytes, gpu_label = "hip", vram, str(dev.get("name") or "AMD GPU")
    return backend, vram_bytes, gpu_label


def _first_nonneg_int(*values: JSONValue) -> int | None:
    for val in values:
        if not isinstance(val, bool) and isinstance(val, (int, float)) and val >= 0:
            return int(val)
    return None


def _extract_hardware_profile(hardware: JSONRecord) -> JSONRecord:
    system = str(hardware.get("platform") or "")
    mem, storage = _as_dict(hardware.get("memory")), _as_dict(hardware.get("storage"))
    ram_total = valid_bytes(hardware.get("memory_total_bytes")) or valid_bytes(mem.get("total_bytes")) or 0
    ram_avail = valid_bytes(hardware.get("memory_available_bytes")) or valid_bytes(mem.get("available_bytes"))
    disk_free = _first_nonneg_int(
        hardware.get("models_disk_free_bytes"), hardware.get("disk_free_bytes"),
        storage.get("models_disk_free_bytes"), storage.get("disk_free_bytes"),
    )
    devices = _dict_items(_as_dict(hardware.get("gpu")).get("devices"))
    apple = _detect_apple_metal(hardware, devices, system, ram_total)
    backend, vram_bytes, gpu_label = apple if apple is not None else _detect_discrete_gpu(devices)
    return {
        "platform": system or "Unknown", "backend": backend,
        "ram_total_bytes": ram_total, "ram_available_bytes": ram_avail,
        "vram_bytes": vram_bytes, "disk_free_bytes": disk_free, "gpu_label": gpu_label,
    }


@dataclass(frozen=True, slots=True)
class _FitContext:
    system: str
    backend: str
    ram_total: int
    vram_bytes: int
    disk_free: int | None
    est_mem: int
    min_ram: int
    min_disk: int
    min_vram: int | None
    max_vram: int | None
    cap_bytes: int
    ratio: float
    is_hybrid: bool

    def result(
        self,
        level: str,
        reason_code: str,
        *,
        reason_bytes: int | None = None,
        reason_text: str | None = None,
    ) -> JSONRecord:
        out: JSONRecord = {
            "level": level,
            "backend": self.backend,
            "reason_code": reason_code,
            "mem_used_bytes": self.est_mem,
            "mem_cap_bytes": self.cap_bytes,
            "mem_ratio": self.ratio,
        }
        if reason_bytes is not None:
            out["reason_bytes"] = reason_bytes
        if reason_text is not None:
            out["reason_text"] = reason_text
        return out


def _mem_ratio(est_mem: int, cap_bytes: int) -> float:
    return round(min(1.0, est_mem / cap_bytes), 3) if cap_bytes > 0 else 1.0


def _build_fit_context(artifact: JSONRecord, profile: JSONRecord, hw: JSONRecord) -> _FitContext:
    system = str(hw.get("platform") or "")
    backend = str(hw.get("backend") or "cpu")
    ram_total = _as_int(hw.get("ram_total_bytes"))
    vram_bytes = _as_int(hw.get("vram_bytes"))
    disk_free = _opt_int(hw.get("disk_free_bytes"))
    engine = str(profile.get("engine") or "llama-cpp")
    is_hybrid = engine in ("strata", "strata-poly")
    dl_bytes = _as_int(artifact.get("download_bytes"))
    est_mem = _as_int(profile.get("estimated_mem_bytes")) or int(dl_bytes * 1.2) + GIB
    min_ram = _as_int(profile.get("min_ram_bytes")) or est_mem
    min_disk = _as_int(profile.get("min_disk_bytes")) or int(dl_bytes * 1.15) + GIB
    cap_bytes = ram_total if (is_hybrid or backend == "cpu") else vram_bytes
    return _FitContext(
        system=system,
        backend=backend,
        ram_total=ram_total,
        vram_bytes=vram_bytes,
        disk_free=disk_free,
        est_mem=est_mem,
        min_ram=min_ram,
        min_disk=min_disk,
        min_vram=_opt_int(profile.get("min_vram_bytes")),
        max_vram=_opt_int(profile.get("max_vram_bytes")),
        cap_bytes=cap_bytes,
        ratio=_mem_ratio(est_mem, cap_bytes),
        is_hybrid=is_hybrid,
    )


def _apply_platform_gate(artifact: JSONRecord, profile: JSONRecord, ctx: _FitContext) -> _FitContext | JSONRecord:
    platforms = profile.get("platforms")
    if not isinstance(platforms, dict) or not platforms:
        art_plat = str(artifact.get("platform") or "").strip().lower()
        if art_plat.startswith("darwin"):
            platforms = {"Darwin": ["metal"]}
        elif art_plat.startswith("linux"):
            platforms = {"Linux": ["cuda", "rocm", "cpu"]}
        elif art_plat.startswith("windows"):
            platforms = {"Windows": ["cuda", "rocm", "cpu"]}
        else:
            return ctx
    allowed = _str_items(platforms.get(ctx.system))
    if not allowed:
        return ctx.result("incompatible", "platform_unsupported", reason_text="/".join(sorted(platforms)))
    if ctx.backend in allowed:
        return ctx
    if "cpu" in allowed and not ctx.is_hybrid:
        return replace(ctx, backend="cpu", cap_bytes=ctx.ram_total, ratio=_mem_ratio(ctx.est_mem, ctx.ram_total))
    return ctx.result("incompatible", "backend_unsupported", reason_text="/".join(allowed))


def _evaluate_hybrid_fit(profile: JSONRecord, ctx: _FitContext) -> JSONRecord:
    sizing = _as_dict(profile.get("polystrata_sizing"))
    if ctx.system == "Darwin":
        mac_res = _as_int(sizing.get("mac_resident_bytes")) or ctx.est_mem
        mac_budget = int(ctx.ram_total * (0.75 if ctx.ram_total < 64 * GIB else 0.70))
        if ctx.ram_total <= 0 or mac_res > mac_budget:
            return ctx.result("incompatible", "insufficient_ram", reason_bytes=int(mac_res / 0.70))
        return ctx.result("hybrid", "hybrid_offload")
    need_vram = ctx.min_vram or 0
    need_ram = _as_int(sizing.get("ram_needed_bytes")) or ctx.min_ram
    if need_vram > 0 and ctx.vram_bytes + _VRAM_TOLERANCE < need_vram:
        return ctx.result("incompatible", "insufficient_vram", reason_bytes=need_vram)
    if ctx.ram_total > 0 and ctx.ram_total + int(1.5 * GIB) < need_ram:
        return ctx.result("incompatible", "insufficient_ram", reason_bytes=need_ram)
    return ctx.result("hybrid", "hybrid_offload")


def _score_gpu_headroom(ctx: _FitContext) -> JSONRecord:
    if ctx.cap_bytes >= int(ctx.est_mem * 1.35):
        return ctx.result("optimal", "optimal_headroom")
    if ctx.cap_bytes >= int(ctx.est_mem * 1.05):
        return ctx.result("fits", "fits_recommended_context")
    if ctx.cap_bytes >= int(ctx.est_mem * 0.90):
        return ctx.result("tight", "tight_memory")
    return ctx.result("incompatible", "insufficient_vram", reason_bytes=max(ctx.est_mem, ctx.min_vram or 0))


def _evaluate_standard_fit(ctx: _FitContext) -> JSONRecord:
    if ctx.min_vram and ctx.backend != "cpu" and ctx.vram_bytes + _VRAM_TOLERANCE < ctx.min_vram:
        return ctx.result("incompatible", "insufficient_vram", reason_bytes=ctx.min_vram)
    if ctx.max_vram and ctx.vram_bytes > ctx.max_vram:
        return ctx.result("fits", "smaller_tier_available")
    if ctx.ram_total > 0 and ctx.ram_total < ctx.min_ram:
        return ctx.result("incompatible", "insufficient_ram", reason_bytes=ctx.min_ram)
    if ctx.backend == "cpu":
        return ctx.result("fits", "cpu_runs") if ctx.cap_bytes >= int(ctx.est_mem * 1.4) else ctx.result("tight", "tight_memory")
    return _score_gpu_headroom(ctx)


def evaluate_artifact_fit(artifact: JSONRecord, profile: JSONRecord, hw: JSONRecord) -> JSONRecord:
    """Compute unified 5-tier fit_level + memory bar metrics for one artifact run profile."""
    ctx = _build_fit_context(artifact, profile, hw)
    gated = _apply_platform_gate(artifact, profile, ctx)
    if isinstance(gated, dict):
        return gated
    if gated.disk_free is not None and gated.disk_free < gated.min_disk:
        return gated.result("incompatible", "insufficient_disk", reason_bytes=gated.min_disk)
    return _evaluate_hybrid_fit(profile, gated) if gated.is_hybrid else _evaluate_standard_fit(gated)


def _evidence_suite_rank(ev: JSONRecord) -> int:
    suite = str(ev.get("suite") or "")
    return 2 if suite == "zh-core" else (1 if suite else 0)


def _best_evidence_for_backend(artifact: JSONRecord, backend: str) -> JSONRecord | None:
    matched = [ev for ev in _dict_items(artifact.get("evidence")) if backend in _str_items(ev.get("backends"))]
    return deepcopy(max(matched, key=_evidence_suite_rank)) if matched else None


def _profile_args_for_backend(profile: JSONRecord, backend: str) -> list[str]:
    if backend == "cpu":
        return _str_items(profile.get("cpu_recommended_args"))
    allowed = profile.get("recommended_args_backends")
    if isinstance(allowed, list) and backend not in allowed:
        return []
    return _str_items(profile.get("recommended_args"))


def _evaluate_variant(artifact: JSONRecord, hw: JSONRecord) -> JSONRecord:
    profiles = _dict_items(artifact.get("profiles"))
    profile = profiles[0] if profiles else {}
    fit = evaluate_artifact_fit(artifact, profile, hw)
    fit_backend = str(fit.get("backend") or "cpu")
    ev = _best_evidence_for_backend(artifact, fit_backend)
    urls = artifact_urls(artifact)
    ps = _as_dict(_as_dict(artifact.get("sources")).get("polystrata"))
    return {
        "id": artifact["id"],
        "title": artifact["title"],
        "summary": artifact["summary"],
        "note": artifact.get("note"),
        "format": artifact["format"],
        "quantization": artifact["quantization"],
        "publisher": artifact["publisher"],
        "platform": artifact["platform"],
        "download_bytes": artifact["download_bytes"],
        "sha256": artifact.get("sha256", ""),
        "engine": profile.get("engine", "llama-cpp"),
        "recommended_context": profile.get("recommended_context", 8192),
        "recommended_args": _profile_args_for_backend(profile, fit_backend),
        "quality_rank": profile.get("quality_rank", 0),
        "curation_tier": artifact.get("curation_tier", "pending"),
        "url": urls["url"],
        "mirror_label": urls["mirror_label"],
        "mirror_url": urls["mirror_url"],
        "homepage_url": urls["homepage_url"],
        "polystrata_family": ps.get("family", ""),
        "polystrata_model": ps.get("size", ""),
        "fit": fit,
        "evidence": ev,
    }


def _variant_sort_key(variant: JSONRecord, system: str) -> tuple[int, int, int, float, int]:
    fit_level = str(_as_dict(variant.get("fit")).get("level") or "")
    fit_rank = _FIT_RANK.get(fit_level, 0)
    is_verified = 1 if variant.get("curation_tier") == "verified" else 0
    prefers_mlx = 1 if (system == "Darwin" and variant.get("engine") == "mlx-lm") else 0
    speed = _as_float(_as_dict(variant.get("evidence")).get("speed_tps"))
    return (fit_rank, is_verified, prefers_mlx, speed, _as_int(variant.get("quality_rank")))


def _best_fit_level(fam: JSONRecord) -> str:
    return str(_as_dict(_as_dict(fam.get("best_variant")).get("fit")).get("level") or "")


def _spotlight_sort_key(fam: JSONRecord) -> tuple[int, int, float, int]:
    ev = _as_dict(_as_dict(fam.get("best_variant")).get("evidence"))
    return (
        min(_FIT_RANK.get(_best_fit_level(fam), 0), 3),
        _evidence_suite_rank(ev),
        _as_float(ev.get("pass_rate")),
        _as_int(fam.get("featured_rank")),
    )


def _spotlight_pick(role: str, fam: JSONRecord) -> dict[str, str]:
    return {
        "role": role,
        "family_id": str(fam["id"]),
        "artifact_id": str(_as_dict(fam.get("best_variant"))["id"]),
    }


def _build_spotlight(families: list[JSONRecord]) -> JSONRecord:
    eligible = [
        fam for fam in families
        if fam.get("curation_tier") == "verified" and _best_fit_level(fam) != "incompatible"
    ]
    if not eligible:
        return {"primary": None, "side_picks": []}

    eligible.sort(key=_spotlight_sort_key, reverse=True)
    used: set[str] = {str(eligible[0]["id"])}
    primary = _spotlight_pick("primary", eligible[0])
    side_picks: list[dict[str, str]] = []

    def _pick(role: str, pred: Callable[[JSONRecord], bool]) -> None:
        for fam in eligible:
            fid = str(fam["id"])
            if fid not in used and pred(fam):
                used.add(fid)
                side_picks.append(_spotlight_pick(role, fam))
                return

    _pick("coding", lambda f: "coding" in _str_items(f.get("intents")))
    _pick("fast", lambda f: "fast" in _str_items(f.get("intents")))
    _pick("stretch", lambda f: _best_fit_level(f) == "hybrid" or "quality" in _str_items(f.get("intents")))
    for fam in eligible:
        if len(side_picks) >= 3:
            break
        fid = str(fam["id"])
        if fid not in used:
            used.add(fid)
            side_picks.append(_spotlight_pick("balanced", fam))
    return {"primary": primary, "side_picks": side_picks}


def _filter_variants_by_engine(variants: list[JSONRecord], engine: str) -> list[JSONRecord]:
    if engine == "all":
        return variants
    if engine == "strata":
        return [v for v in variants if v.get("engine") in ("strata", "strata-poly")]
    return [v for v in variants if v.get("engine") == engine]


def _collect_pending_variants(fam: JSONRecord, variants: list[JSONRecord]) -> list[JSONRecord]:
    out: list[JSONRecord] = []
    for variant in variants:
        fit = _as_dict(variant.get("fit"))
        if variant.get("curation_tier") == "pending" and fit.get("level") != "incompatible":
            out.append({
                "family_id": fam["id"],
                "family_title": fam["title"],
                "artifact_id": variant["id"],
                "quantization": variant["quantization"],
                "engine": variant["engine"],
                "download_bytes": variant["download_bytes"],
                "fit": fit,
            })
    return out


def _matches_family_filters(
    fam: JSONRecord,
    best: JSONRecord,
    *,
    intent: str,
    curation: str,
    only_compatible: bool,
) -> bool:
    if intent != "all" and intent not in _str_items(fam.get("intents")):
        return False
    if curation != "all" and fam.get("curation_tier") != curation:
        return False
    return not (only_compatible and _as_dict(best.get("fit")).get("level") == "incompatible")


def _build_family_entry(fam: JSONRecord, best: JSONRecord, variants: list[JSONRecord]) -> JSONRecord:
    return {
        "id": fam["id"],
        "title": fam["title"],
        "publisher": fam["publisher"],
        "architecture": fam["architecture"],
        "params": fam["params"],
        "license": fam.get("license", ""),
        "max_context": fam["max_context"],
        "intents": _str_items(fam.get("intents")),
        "capabilities": _str_items(fam.get("capabilities")),
        "featured_rank": fam["featured_rank"],
        "curation_tier": fam.get("curation_tier", "pending"),
        "summary": fam["summary"],
        "best_variant": best,
        "variants": variants,
    }


def _family_sort_key(fam: JSONRecord, *, intent: str) -> tuple[int, int, float, int]:
    best = _as_dict(fam.get("best_variant"))
    speed = _as_float(_as_dict(best.get("evidence")).get("speed_tps")) if intent == "fast" else 0.0
    return (
        1 if fam.get("curation_tier") == "verified" else 0,
        _FIT_RANK.get(_best_fit_level(fam), 0),
        speed,
        _as_int(fam.get("featured_rank")),
    )


def recommend_catalog(
    catalog: JSONRecord,
    hardware: JSONRecord,
    *,
    intent: str = "all",
    curation: str = "all",
    engine: str = "all",
    only_compatible: bool = False,
) -> JSONRecord:
    """Evaluate all curated models for one hardware snapshot and return unified snapshot."""
    hw = _extract_hardware_profile(hardware)
    platform = str(hw["platform"])
    evaluated_families: list[JSONRecord] = []
    pending_for_hw: list[JSONRecord] = []
    verified_count = pending_count = compatible_count = total_artifacts = 0

    for fam in _dict_items(catalog.get("models")):
        if fam.get("status", "active") != "active":
            continue
        all_variants = [_evaluate_variant(art, hw) for art in _dict_items(fam.get("artifacts"))]
        total_artifacts += len(all_variants)
        variants = _filter_variants_by_engine(all_variants, engine)
        if not variants:
            continue
        variants.sort(key=lambda v: _variant_sort_key(v, platform), reverse=True)
        best = variants[0]
        pending_for_hw.extend(_collect_pending_variants(fam, variants))
        verified_count += 1 if fam.get("curation_tier") == "verified" else 0
        pending_count += 0 if fam.get("curation_tier") == "verified" else 1
        compatible_count += 1 if _as_dict(best.get("fit")).get("level") != "incompatible" else 0
        if _matches_family_filters(fam, best, intent=intent, curation=curation, only_compatible=only_compatible):
            evaluated_families.append(_build_family_entry(fam, best, variants))

    evaluated_families.sort(key=lambda f: _family_sort_key(f, intent=intent), reverse=True)
    return {
        "schema_version": 1,
        "definition": "model-catalog-recommendation.v1",
        "source_kind": catalog.get("_source_kind", "bundled"),
        "hardware": hw,
        "spotlight": _build_spotlight(evaluated_families),
        "families": evaluated_families,
        "pending_for_hardware": pending_for_hw,
        "stats": {
            "family_count": len(evaluated_families),
            "artifact_count": total_artifacts,
            "verified_count": verified_count,
            "pending_count": pending_count,
            "compatible_count": compatible_count,
        },
    }

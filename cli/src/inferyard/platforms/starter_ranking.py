"""Fit-level grading and diverse alternative selection for starter recommendations."""

from __future__ import annotations

from inferyard.platforms.polystrata_sizing import GIB

_POLY_DISK_COMFORT_HEADROOM = 10 * GIB
_FALLBACK_DISK_COMFORT_HEADROOM = 2 * GIB
_PC_RAM_COMFORT_HEADROOM = 2 * GIB
_PC_VRAM_COMFORT_HEADROOM = 1 * GIB


def polystrata_fit_level(
    *,
    backend: str,
    engine_core: str,
    ram_total: int,
    ram_available: int | None,
    est_ram: int,
    disk_free: int,
    need_disk: int,
    metal_budget: int | None = None,
    vram: int | None = None,
    min_vram: int = 0,
    beside_gib: float = 0.0,
    poly_ram_need_gb: float | None = None,
) -> str:
    """Return 'tight' when the model fits only near hardware headroom limits, else 'fits'."""
    if disk_free - need_disk < _POLY_DISK_COMFORT_HEADROOM:
        return "tight"
    if ram_available is not None and ram_available < int(est_ram * 0.6):
        return "tight"
    if backend == "metal":
        if metal_budget is not None and est_ram > int(metal_budget * 0.85):
            return "tight"
        return "fits"
    if vram is not None and vram < min_vram + _PC_VRAM_COMFORT_HEADROOM:
        return "tight"
    if engine_core == "strata-poly":
        if vram is not None and (vram / GIB) < beside_gib + 3.0:
            return "tight"
        if poly_ram_need_gb is not None and (ram_total / GIB) < poly_ram_need_gb + 2.0:
            return "tight"
        return "fits"
    if ram_total < est_ram + _PC_RAM_COMFORT_HEADROOM:
        return "tight"
    return "fits"


def fallback_fit_level(
    *,
    ram_capacity: int,
    ram_available: int | None,
    min_ram_bytes: int,
    disk_free: int,
    min_disk_bytes: int,
) -> str:
    """Return 'tight' when a llama.cpp fallback model fits near memory or disk limits."""
    if ram_capacity < int(min_ram_bytes * 1.25):
        return "tight"
    if ram_available is not None and ram_available < int(min_ram_bytes * 0.6):
        return "tight"
    if disk_free - min_disk_bytes < _FALLBACK_DISK_COMFORT_HEADROOM:
        return "tight"
    return "fits"


def _pick_first(candidates: list[dict], predicate) -> dict | None:
    return next((item for item in candidates if predicate(item)), None)


def select_polystrata_alternatives(
    chosen: dict, remaining: list[dict], *, limit: int = 2
) -> list[dict]:
    """Pick diverse PolyStrata alternatives (balanced + lightweight) for flat card comparison."""
    if not remaining or limit <= 0:
        return []

    chosen_family = chosen.get("family")
    chosen_core = chosen.get("engine_core")
    chosen_dl = int(chosen.get("estimated_download_bytes") or 0)
    picked: list[dict] = []
    picked_ids: set[str] = set()
    picked_families: set[str] = {chosen_family} if isinstance(chosen_family, str) else set()

    def _add(item: dict | None) -> None:
        if item is not None and item["model_id"] not in picked_ids and len(picked) < limit:
            picked.append(item)
            picked_ids.add(item["model_id"])
            fam = item.get("family")
            if isinstance(fam, str) and fam:
                picked_families.add(fam)

    # Slot 1: balanced alternative (prefer distinct family, or a non-tight fit if chosen is tight).
    if chosen_core == "strata":
        balanced = (
            _pick_first(
                remaining,
                lambda x: x.get("engine_core") == "strata" and x.get("family") != chosen_family,
            )
            or _pick_first(remaining, lambda x: x.get("engine_core") == "strata")
            or _pick_first(remaining, lambda x: x.get("family") != chosen_family)
            or remaining[0]
        )
    elif chosen.get("fit_level") == "tight":
        balanced = (
            _pick_first(
                remaining,
                lambda x: x.get("fit_level") == "fits" and x.get("family") != chosen_family,
            )
            or _pick_first(remaining, lambda x: x.get("fit_level") == "fits")
            or _pick_first(remaining, lambda x: x.get("family") != chosen_family)
            or remaining[0]
        )
    else:
        balanced = (
            _pick_first(remaining, lambda x: x.get("family") != chosen_family) or remaining[0]
        )
    _add(balanced)

    # Slot 2: lightweight alternative (strata-poly on strata hosts, preferring unseen families).
    if len(picked) < limit:
        pool = [item for item in remaining if item["model_id"] not in picked_ids]
        has_strata_poly = chosen_core == "strata-poly" or any(
            item.get("engine_core") == "strata-poly" for item in picked
        )
        if not has_strata_poly:
            lightweight = _pick_first(
                pool,
                lambda x: x.get("engine_core") == "strata-poly"
                and x.get("family") not in picked_families,
            ) or _pick_first(pool, lambda x: x.get("engine_core") == "strata-poly")
        else:
            ref_dl = min(
                [chosen_dl, *(int(item.get("estimated_download_bytes") or 0) for item in picked)]
            )
            smaller = [
                item for item in pool if int(item.get("estimated_download_bytes") or 0) < ref_dl
            ]
            unseen_smaller = [item for item in smaller if item.get("family") not in picked_families]
            light_pool = unseen_smaller or smaller or [
                item for item in pool if item.get("family") not in picked_families
            ]
            if light_pool:
                lightweight = min(
                    light_pool,
                    key=lambda x: (
                        0 if x.get("fit_level") == "fits" else 1,
                        int(x.get("estimated_download_bytes") or 0),
                        -int(x.get("quality_rank") or 0),
                    ),
                )
            else:
                lightweight = None
        _add(lightweight)

    # Fill any remaining slots in quality order without duplicates.
    for item in remaining:
        if len(picked) >= limit:
            break
        _add(item)

    return picked


def assign_polystrata_tiers(chosen: dict, poly_alts: list[dict]) -> dict[str, str]:
    """Map selected model_ids to presentation tiers ('best' / 'balanced' / 'lightweight')."""
    tiers: dict[str, str] = {chosen["model_id"]: "best"}
    chosen_dl = int(chosen.get("estimated_download_bytes") or 0)
    chosen_core = chosen.get("engine_core")

    if len(poly_alts) == 1:
        only = poly_alts[0]
        only_dl = int(only.get("estimated_download_bytes") or 0)
        is_light = (chosen_core == "strata" and only.get("engine_core") == "strata-poly") or (
            chosen_dl > 0 and only_dl <= int(chosen_dl * 0.65)
        )
        tiers[only["model_id"]] = "lightweight" if is_light else "balanced"
        return tiers

    for idx, item in enumerate(poly_alts):
        if idx == 0:
            tiers[item["model_id"]] = "balanced"
        elif idx == 1:
            tiers[item["model_id"]] = "lightweight"
        else:
            tiers[item["model_id"]] = "balanced"
    return tiers


def select_benchmark_starter_cards(
    *,
    system: str | None,
    poly_fits: list[dict],
    mlx_fits: list[dict],
    ninfer_fits: list[dict],
    fallback_fits: list[dict],
    vram_bytes: int | None = None,
) -> tuple[dict, list[tuple[dict, str]], dict[str, str]]:
    """Select primary ('best') and up to 3 diverse alternatives across engines and tiers."""
    if system == "Darwin" and mlx_fits:
        chosen = mlx_fits[0]
    else:
        combined = sorted(
            [*poly_fits, *mlx_fits, *ninfer_fits, *fallback_fits],
            key=lambda item: item["quality_rank"],
            reverse=True,
        )
        chosen = combined[0]

    poly_tiers: dict[str, str] = {}
    if chosen["engine"] == "polystrata":
        extra_engines = [
            pool[0]
            for pool in (mlx_fits, ninfer_fits, fallback_fits)
            if pool
        ]
        extra_slots = min(2, len(extra_engines))
        poly_limit = max(1, 3 - extra_slots)
        poly_alts = select_polystrata_alternatives(chosen, poly_fits[1:], limit=poly_limit)
        poly_tiers = assign_polystrata_tiers(chosen, poly_alts)
        alts: list[tuple[dict, str]] = [
            (item, poly_tiers[item["model_id"]]) for item in poly_alts
        ]
        alt_tier_names = ("lightweight", "fallback")
        for idx, extra in enumerate(extra_engines[: 3 - len(alts)]):
            alts.append((extra, alt_tier_names[min(idx, len(alt_tier_names) - 1)]))
        return chosen, alts, poly_tiers

    if poly_fits:
        poly_tiers = assign_polystrata_tiers(poly_fits[0], poly_fits[1:3])

    all_other = sorted(
        [
            item
            for item in (*mlx_fits, *ninfer_fits, *fallback_fits, *poly_fits)
            if item["model_id"] != chosen["model_id"]
        ],
        key=lambda item: item["quality_rank"],
        reverse=True,
    )
    if not all_other:
        return chosen, [], poly_tiers

    picked: list[tuple[dict, str]] = []
    picked_ids: set[str] = {chosen["model_id"]}

    def _take(item: dict | None, tier: str) -> None:
        if item is not None and item["model_id"] not in picked_ids and len(picked) < 3:
            picked.append((item, tier))
            picked_ids.add(item["model_id"])

    # Slot 1: second-highest benchmarked option overall.
    _take(all_other[0], "balanced")

    # Slot 2: diverse engine on Apple Silicon (e.g. vllm-metal) when competitive, else next best.
    rem = [item for item in all_other if item["model_id"] not in picked_ids]
    if system == "Darwin":
        alt_eng = _pick_first(
            rem,
            lambda x: x["engine"] != chosen["engine"] and int(x.get("quality_rank") or 0) >= 85,
        )
        _take(alt_eng or (rem[0] if rem else None), "balanced")
    elif rem:
        _take(rem[0], "balanced")

    # Slot 3: lightweight / fast-resident option.
    rem = [item for item in all_other if item["model_id"] not in picked_ids]
    chosen_dl = int(chosen.get("estimated_download_bytes") or 0)
    chosen_ram = int(chosen.get("estimated_ram_bytes") or 0)
    light: dict | None = None
    if ninfer_fits:
        light = _pick_first(
            rem,
            lambda x: x["engine"] == "ninfer"
            and (chosen_dl <= 0 or int(x.get("estimated_download_bytes") or 0) < chosen_dl),
        )
    if light is None and vram_bytes is not None and 0 < vram_bytes < 4 * GIB:
        light = _pick_first(
            rem,
            lambda x: int(x.get("estimated_download_bytes") or 0) <= int(vram_bytes * 0.85),
        )
    if light is None and chosen_dl > 0:
        max_light_dl = min(int(chosen_dl * 0.6), 8 * GIB)
        max_light_ram = min(int(chosen_ram * 0.5), 12 * GIB) if chosen_ram > 0 else 12 * GIB
        light = _pick_first(
            rem,
            lambda x: int(x.get("estimated_download_bytes") or 0) <= max_light_dl
            and int(x.get("estimated_ram_bytes") or 0) <= max_light_ram,
        )
    _take(light or (rem[0] if rem else None), "lightweight")

    for item in all_other:
        if len(picked) >= 3:
            break
        _take(item, "fallback")

    return chosen, picked, poly_tiers

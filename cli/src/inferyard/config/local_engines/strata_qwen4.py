"""Qwen4-35B-A3B prepared asset validation for Strata run configs."""

from __future__ import annotations

from collections.abc import Callable
from pathlib import Path

from inferyard.platforms.gguf_metadata import read_metadata
from inferyard.provisioning.preparation_io import PreparationError, read_json

QWEN4_ARCH = "qwen4exp_q4_lite"
QWEN4_GGUF_ARCH = "qwen4exp"
QWEN4_MODEL_PREFIX = "qwen4-35b-a3b-"
QWEN4_TIERS = ("compact", "balanced", "ultra")


def is_qwen4_payload(payload: dict) -> bool:
    model_name = payload.get("model_name")
    return payload.get("arch") == QWEN4_ARCH or (
        isinstance(model_name, str) and model_name.lower().startswith(QWEN4_MODEL_PREFIX)
    )


def qwen4_prepared_reasoning_mode(model_input: Path) -> str | None:
    """Return the budget mode implied by a prepared config without overriding its Effort."""
    config = model_input if model_input.is_file() and model_input.suffix == ".json" else None
    if model_input.is_dir():
        matches = sorted(model_input.glob("strata-*.json"))
        config = matches[0] if len(matches) == 1 else None
    if config is None:
        return None
    try:
        payload = read_json(config, "polystrata_config_invalid")
    except PreparationError:
        return None
    if not isinstance(payload, dict) or not is_qwen4_payload(payload):
        return None
    effort = payload.get("reasoning_effort") or payload.get("effort") or payload.get("thinking")
    if effort is None:
        return "on"
    return "off" if str(effort).strip().lower() in ("off", "none", "false") else "on"


def _tier(payload: dict) -> str | None:
    model_name = payload.get("model_name")
    if not isinstance(model_name, str):
        return None
    name = model_name.lower()
    if not name.startswith(QWEN4_MODEL_PREFIX):
        return None
    tier = name[len(QWEN4_MODEL_PREFIX) :]
    return tier if tier in QWEN4_TIERS else None


def _arg_values(args: list, flag: str) -> list[str]:
    values: list[str] = []
    for index, item in enumerate(args):
        if not isinstance(item, str):
            continue
        if item == flag and index + 1 < len(args) and isinstance(args[index + 1], str):
            values.append(args[index + 1])
        elif item.startswith(flag + "="):
            values.append(item.split("=", 1)[1])
    return values


def _required_path(
    raw: str,
    bases: tuple[Path, ...],
    resolve_ref: Callable[[str, tuple[Path, ...]], Path | None],
    *,
    directory: bool | None = False,
) -> Path:
    resolved = resolve_ref(raw.strip(), bases) if raw.strip() else None
    wrong_kind = resolved is not None and (
        (directory is True and not resolved.is_dir())
        or (directory is False and not resolved.is_file())
    )
    if resolved is None or wrong_kind:
        raise PreparationError("polystrata_config_model_missing")
    return resolved


def _validate_experts(
    payload: dict,
    model_asset: Path,
    metadata: dict | None = None,
) -> None:
    tier = _tier(payload)
    expected_name = f"Qwen4-35B-A3B-{tier.title()}.strata" if tier else None
    raw = (metadata or {}).get("qwen4exp.strata_experts")
    experts = Path(raw) if isinstance(raw, str) and raw.strip() else model_asset
    if not experts.is_absolute() and raw:
        experts = model_asset.parent / experts
    if (
        tier is None
        or expected_name is None
        or experts.name != expected_name
        or not experts.is_file()
    ):
        raise PreparationError("polystrata_model_unsupported")
    declared_tier = (metadata or {}).get("qwen4exp.strata_tier")
    if declared_tier is not None and str(declared_tier).strip().lower() != tier:
        raise PreparationError("polystrata_model_unsupported")


def _validate_mtp_payload(payload: dict, path: Path) -> None:
    if path.is_file():
        valid = path.stat().st_size > 0
    elif path.is_dir():
        dense = path / "dense.bin"
        valid = dense.is_file() and dense.stat().st_size > 0
        if _tier(payload) is not None:
            gguf = path.parent / "mtp-q2_0.gguf"
            valid = valid and gguf.is_file() and gguf.stat().st_size > 0
    else:
        valid = False
    if not valid:
        raise PreparationError("polystrata_config_model_missing")


def validate_qwen4_assets(
    payload: dict,
    model_asset: Path,
    bases: tuple[Path, ...],
    resolve_ref: Callable[[str, tuple[Path, ...]], Path | None],
) -> None:
    """Validate the prepared files that the upstream Qwen4 engine will open."""
    args = payload.get("args") if isinstance(payload.get("args"), list) else []
    qwen4 = is_qwen4_payload(payload)
    metadata: dict | None = None
    if model_asset.is_file() and model_asset.suffix.lower() == ".gguf" and qwen4:
        try:
            metadata = read_metadata(
                model_asset,
                extra_keys=("qwen4exp.strata_experts", "qwen4exp.strata_tier"),
            )
        except (OSError, ValueError, UnicodeError) as exc:
            raise PreparationError("invalid_input") from exc
        if metadata.get("general.architecture") != QWEN4_GGUF_ARCH:
            raise PreparationError("polystrata_gguf_architecture_unsupported")
    if not qwen4:
        if model_asset.suffix.lower() == ".strata":
            raise PreparationError("polystrata_model_unsupported")
        return

    if model_asset.suffix.lower() == ".strata":
        _validate_experts(payload, model_asset)
    elif metadata is not None:
        if metadata.get("qwen4exp.strata_experts"):
            _validate_experts(payload, model_asset, metadata)
        dense = _arg_values(args, "--native-dense-gguf")
        packs = _arg_values(args, "--pack")
        if not dense or len(packs) != 1:
            raise PreparationError("polystrata_config_model_missing")
        for raw in dense:
            _required_path(raw, bases, resolve_ref)
        _required_path(packs[0], bases, resolve_ref, directory=True)
    else:
        raise PreparationError("polystrata_model_unsupported")

    ple = _arg_values(args, "--ple-gguf")
    if len(ple) != 1:
        raise PreparationError("polystrata_config_model_missing")
    _required_path(ple[0], bases, resolve_ref)
    for key in ("qwen4_mtp", "qwen4_loop"):
        raw = payload.get(key)
        if raw is not None:
            if not isinstance(raw, str):
                raise PreparationError("polystrata_config_model_missing")
            resolved = _required_path(raw, bases, resolve_ref, directory=None)
            if key == "qwen4_mtp":
                _validate_mtp_payload(payload, resolved)

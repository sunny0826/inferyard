"""Rebind PolyStrata model JSON configs to the selected installation runtime."""

from __future__ import annotations

from collections.abc import Callable
from dataclasses import dataclass
from pathlib import Path
from typing import TypedDict, Unpack

from inferyard.contracts.json_digest import JSONRecord, JSONValue
from inferyard.platforms.local_engines.detect_polystrata import (
    POLYSTRATA_BUILD_JSON_NAMES, _is_usable_binary, find_polystrata_engine_binaries,
    read_build_backend,
)
from inferyard.platforms.local_engines.strata_layout import resolve_q4_lite_reference, versioned_terminal
from inferyard.provisioning.preparation_io import PreparationError

from .polystrata_assets import (
    LEGACY_MODEL_PATH_KEYS, SAFE_DERIVED_KEYS, TOKENIZER_PATH_KEYS, discover_polystrata_lib_dirs,
    is_real_dir, resolve_ref as _default_resolve_ref, set_arg_value as _default_set_arg_value,
)

type _PathTuple = tuple[Path, ...]
type _RefResolver = Callable[[str, _PathTuple], Path | None]


@dataclass(frozen=True)
class _RebindCtx:
    inst_root: Path
    data_dir: Path | None
    runtime_roots: _PathTuple
    orig_bases: _PathTuple
    resolve_ref: _RefResolver
    system: str

_PATH_FLAGS = frozenset({
    "--model", "--native", "--native-dense-gguf", "--loop-adapter", "--pack",
    "--ple-gguf", "--embd-gguf", "--draft-model", "--mmproj",
})


def _in_roots(path: Path, roots: tuple[Path, ...]) -> bool:
    return any(path.is_relative_to(root) for root in roots)


def _is_int_text(value: str) -> bool:
    try:
        int(value.strip())
        return True
    except ValueError:
        return False


def _runtime_roots(installation: dict) -> tuple[Path, ...]:
    return tuple(
        cand.resolve(strict=True)
        for raw in installation.get("runtime_roots") or ()
        if isinstance(raw, str) and raw.strip() and (cand := Path(raw)).exists() and not cand.is_symlink()
    )


def _resolve_q4_lite_target(payload: JSONRecord, trimmed: str, ctx: _RebindCtx) -> Path:
    backend = payload.get("backend")
    norm = backend.strip().lower() if isinstance(backend, str) and backend.strip() else None
    component = resolve_q4_lite_reference(ctx.inst_root, trimmed, ctx.system, norm)
    if component is not None and _in_roots(component, ctx.runtime_roots):
        return component
    raise PreparationError("local_engine_polystrata_engine_missing")


def _resolve_target_exe(payload: JSONRecord, ctx: _RebindCtx, *, is_poly: bool) -> tuple[Path, bool]:
    if isinstance(exe_raw := payload.get("exe"), str) and (trimmed := exe_raw.strip()):
        if trimmed.startswith("component:strata-q4-lite"):
            return _resolve_q4_lite_target(payload, trimmed, ctx), True
        if (resolved_exe := ctx.resolve_ref(trimmed, ctx.orig_bases)) is not None and _in_roots(resolved_exe, ctx.runtime_roots):
            return resolved_exe, False
    binaries = find_polystrata_engine_binaries(ctx.inst_root, platform_system=ctx.system)
    candidate = binaries.get("poly" if is_poly else "strata")
    if candidate is None and not is_poly:
        candidate = binaries.get("poly")
    if candidate is None or not _in_roots(candidate, ctx.runtime_roots):
        raise PreparationError("local_engine_polystrata_engine_missing")
    return candidate, True


def _rebind_vision(
    payload: dict, target_exe: Path, runtime_roots: tuple[Path, ...], orig_bases: tuple[Path, ...],
    *, resolve_ref: Callable[[str, tuple[Path, ...]], Path | None], system: str,
) -> tuple[dict | None, bool]:
    if not isinstance(raw_vision := payload.get("vision"), dict):
        return None, False
    vdict = dict(raw_vision)
    for key in ("mmproj", "model"):
        if isinstance(val := vdict.get(key), str) and val.strip() and (resolved := resolve_ref(val.strip(), orig_bases)):
            vdict[key] = str(resolved)
    if not (isinstance(vexe_raw := vdict.get("exe"), str) and vexe_raw.strip()):
        return vdict, False
    if (resolved_vexe := resolve_ref(vexe_raw.strip(), orig_bases)) is not None and _in_roots(resolved_vexe, runtime_roots):
        vdict["exe"] = str(resolved_vexe)
        return vdict, False
    vexe_name = "strata-vision.exe" if system == "Windows" else "strata-vision"
    candidates = [target_exe.parent / vexe_name, *(r / vexe_name for r in runtime_roots), *(r / "bin" / vexe_name for r in runtime_roots)]
    for cand in candidates:
        if not cand.parent.is_symlink() and _is_usable_binary(cand, system):
            res = cand.resolve(strict=True)
            if _in_roots(res, runtime_roots):
                vdict["exe"] = str(res)
                return vdict, True
    raise PreparationError("local_engine_polystrata_engine_missing")


def _find_inst_expert_profile(inst_root: Path, ep_name: str) -> Path | None:
    term_dir = versioned_terminal(inst_root)
    cand_dirs = (
        *((term_dir / "data",) if term_dir is not None else ()),
        inst_root / "terminal" / "data",
        inst_root / "data",
    )
    for cand_dir in cand_dirs:
        if not cand_dir.is_symlink() and (cand := cand_dir / ep_name).is_file() and not cand.is_symlink():
            return cand.resolve(strict=True)
    return None


def _resolve_expert_profile(
    raw_val: str, orig_bases: _PathTuple, inst_root: Path, data_dir: Path | None,
    *, exe_rebound: bool, resolve_ref: _RefResolver,
) -> tuple[str, bool]:
    if not (trimmed := raw_val.strip()):
        return raw_val, False
    resolved_ep = resolve_ref(trimmed, orig_bases)
    inst_ep = _find_inst_expert_profile(inst_root, Path(trimmed).name)
    if resolved_ep is None:
        return (str(inst_ep), True) if inst_ep is not None else (raw_val, False)
    in_known = resolved_ep.is_relative_to(inst_root) or (data_dir is not None and resolved_ep.is_relative_to(data_dir))
    if not in_known and exe_rebound and resolved_ep.parent.name == "data" and inst_ep is not None:
        return str(inst_ep), True
    return str(resolved_ep), False


def _rewrite_args(
    raw_args: list, orig_bases: tuple[Path, ...], inst_root: Path, data_dir: Path | None,
    *, exe_rebound: bool, resolve_ref: Callable[[str, tuple[Path, ...]], Path | None],
) -> tuple[list[str], bool]:
    out, ep_rebound, idx = [str(x) for x in raw_args], False, 0
    while idx < len(out):
        flag, sep, inline_val = out[idx].partition("=")
        val = inline_val if sep else (out[idx + 1] if idx + 1 < len(out) else None)
        if val is not None:
            new_val, consumed = None, False
            if flag in _PATH_FLAGS or (flag == "--mtp" and not _is_int_text(val)):
                if val.strip() and (resolved := resolve_ref(val.strip(), orig_bases)):
                    new_val = str(resolved)
                consumed = True
            elif flag == "--expert-profile":
                new_val, changed = _resolve_expert_profile(
                    val, orig_bases, inst_root, data_dir, exe_rebound=exe_rebound, resolve_ref=resolve_ref
                )
                ep_rebound, consumed = ep_rebound or changed, True
            if consumed:
                if new_val is not None:
                    if sep:
                        out[idx] = f"{flag}={new_val}"
                    else:
                        out[idx + 1] = new_val
                idx += 1 if sep else 2
                continue
        idx += 1
    return out, ep_rebound


def _effective_config_backend(payload: dict, inst_root: Path, target_exe: Path) -> str | None:
    if isinstance(raw_backend := payload.get("backend"), str) and (norm := raw_backend.strip().lower()):
        return "hip" if norm == "rocm" else norm
    return read_build_backend(inst_root, engine_dir=target_exe.parent)


def _rebind_lib_dirs(payload: dict, discovered_libs: list[str], inst_root: Path) -> list[str]:
    result = list(discovered_libs)
    orig_checkout: Path | None = None
    if isinstance(raw_cwd := payload.get("cwd"), str) and raw_cwd.strip() and Path(raw_cwd.strip()).is_absolute():
        orig_checkout = Path(raw_cwd.strip())
    elif isinstance(payload.get("exe"), str) and Path(payload["exe"].strip()).is_absolute():
        orig_checkout = Path(payload["exe"].strip()).parent.parent
    for entry in payload.get("lib_dirs") or ():
        if not isinstance(entry, str) or not entry.strip() or not is_real_dir(p := Path(entry.strip())):
            continue
        res = p.resolve(strict=True)
        if orig_checkout is not None and orig_checkout != inst_root and (
            p.is_relative_to(orig_checkout) or (orig_checkout.exists() and res.is_relative_to(orig_checkout.resolve()))
        ):
            continue
        if (s := str(res)) not in result:
            result.append(s)
    return result


type _ArgSetter = Callable[[list[str], str, str], list[str]]
type _StrTuple = tuple[str, ...]


class _RebindOptions(TypedDict, total=False):
    model_asset: Path
    model_flag: str | None
    existing_ctx: int | None
    resolved_context: int
    context_size: int | None
    json_model_name: str | None
    resolved_served: str
    served_model: str | None
    is_poly: bool
    system: str
    safe_keys: _StrTuple
    legacy_model_keys: _StrTuple
    tokenizer_keys: _StrTuple
    resolve_ref: _RefResolver
    set_arg_value: _ArgSetter
    include_vision: bool
    managed_log_path: Path | None


def _check_rebound_backend(payload: JSONRecord, ctx: _RebindCtx, target_exe: Path) -> None:
    if isinstance(payload.get("backend"), str) and payload["backend"].strip():
        src_backend = "hip" if (b := payload["backend"].strip().lower()) == "rocm" else b
        expected_backend = "metal" if ctx.system == "Darwin" else read_build_backend(ctx.inst_root, engine_dir=target_exe.parent)
        if expected_backend is not None and src_backend != expected_backend:
            raise PreparationError("polystrata_backend_unsupported")


def _rewrite_config_args(
    payload: JSONRecord, ctx: _RebindCtx, *, exe_rebound: bool, include_vision: bool
) -> tuple[list[str] | None, bool, bool]:
    if not isinstance(raw_args := payload.get("args"), list):
        return None, False, False
    rewritten, ep_rebound = _rewrite_args(
        raw_args, ctx.orig_bases, ctx.inst_root, ctx.data_dir, exe_rebound=exe_rebound, resolve_ref=ctx.resolve_ref
    )
    if include_vision:
        return rewritten, ep_rebound, False
    filtered = [a for a in rewritten if a != "--vision" and not a.startswith("--vision=")]
    return filtered, ep_rebound, len(filtered) != len(rewritten)


def _cwd_outside_install(payload: JSONRecord, inst_root: Path) -> bool:
    if not (isinstance(raw_cwd := payload.get("cwd"), str) and raw_cwd.strip()):
        return False
    cwd_p = Path(raw_cwd.strip())
    return not is_real_dir(cwd_p) or not cwd_p.resolve(strict=True).is_relative_to(inst_root)


def _copy_payload_paths(derived: JSONRecord, payload: JSONRecord, ctx: _RebindCtx, options: _RebindOptions) -> None:
    legacy_keys = options.get("legacy_model_keys", LEGACY_MODEL_PATH_KEYS)
    tok_keys = options.get("tokenizer_keys", TOKENIZER_PATH_KEYS)
    for key in ("qwen4_mtp", "qwen4_loop", *legacy_keys, *tok_keys):
        if isinstance(val := payload.get(key), str) and val.strip() and (resolved := ctx.resolve_ref(val.strip(), ctx.orig_bases)):
            derived[key] = str(resolved)
            if key in tok_keys and "tokenizer" not in derived:
                derived["tokenizer"] = str(resolved)


def _populate_derived_fields(
    derived: JSONRecord, payload: JSONRecord, ctx: _RebindCtx, rewritten_args: list[str] | None,
    options: _RebindOptions,
) -> None:
    model_asset, model_flag = options["model_asset"], options.get("model_flag")
    resolved_context = options["resolved_context"]
    set_arg_value = options.get("set_arg_value", _default_set_arg_value)
    if rewritten_args is not None:
        new_args = set_arg_value(rewritten_args, model_flag, str(model_asset)) if model_flag and model_flag.startswith("--") else list(rewritten_args)
        derived["args"] = set_arg_value(new_args, "--max-ctx" if "--max-ctx" in new_args else "--max-context", str(resolved_context))
    else:
        derived["context"] = resolved_context
    if model_flag and model_flag.startswith("key:"):
        derived[model_flag[4:]] = str(model_asset)
    _copy_payload_paths(derived, payload, ctx, options)


def _build_derived_payload(
    payload: JSONRecord, installation: JSONRecord, ctx: _RebindCtx, target_exe: Path,
    rebound_vision: JSONRecord | None, options: _RebindOptions,
) -> JSONRecord:
    safe_keys = options.get("safe_keys", SAFE_DERIVED_KEYS)
    derived: JSONRecord = {k: payload[k] for k in safe_keys if k in payload}
    logical_exe = payload.get("exe")
    derived["exe"] = logical_exe if isinstance(logical_exe, str) and logical_exe.startswith("component:strata-q4-lite") else str(target_exe)
    derived["cwd"], derived["model_name"] = str(ctx.inst_root), options["resolved_served"]
    if not options.get("include_vision", True):
        derived.pop("vision", None)
    elif rebound_vision is not None:
        derived["vision"] = rebound_vision
    if (managed_log_path := options.get("managed_log_path")) is not None:
        derived["log"] = str(managed_log_path)
    return derived


def _apply_derived_libs(
    derived: JSONRecord, payload: JSONRecord, installation: JSONRecord, target_exe: Path,
    *, exe_rebound: bool, system: str,
) -> None:
    inst_root = Path(str(installation["working_directory"])).resolve(strict=True)
    discovered = discover_polystrata_lib_dirs(
        installation, target_exe, system=system, backend=_effective_config_backend(payload, inst_root, target_exe)
    )
    has_build_meta = any((target_exe.parent / n).is_file() for n in POLYSTRATA_BUILD_JSON_NAMES)
    win_missing = system == "Windows" and not payload.get("lib_dirs") and bool(discovered)
    if (exe_rebound and ("lib_dirs" in derived or has_build_meta or bool(discovered))) or win_missing:
        if (new_libs := _rebind_lib_dirs(payload, discovered, inst_root)) or "lib_dirs" in derived:
            derived["lib_dirs"] = new_libs


def _needs_derived_config(
    payload: JSONRecord, ctx: _RebindCtx, flags: tuple[bool, bool, bool, bool],
    discovered_libs: list[str], options: _RebindOptions,
) -> bool:
    exe_rebound, vision_rebound, arg_vision_stripped, ep_rebound = flags
    include_vision = options.get("include_vision", True)
    managed_log_path = options.get("managed_log_path")
    return any((
        options.get("context_size") is not None and options.get("existing_ctx") != options.get("context_size"),
        options.get("served_model") is not None and options.get("served_model") != options.get("json_model_name"),
        exe_rebound, vision_rebound, not include_vision and ("vision" in payload or arg_vision_stripped),
        managed_log_path is not None and payload.get("log") != str(managed_log_path),
        _cwd_outside_install(payload, ctx.inst_root), ep_rebound,
        ctx.system == "Windows" and not payload.get("lib_dirs") and bool(discovered_libs),
    ))


def rebind_or_keep_polystrata_config(
    payload: JSONRecord, installation: JSONRecord, out_dir: Path, orig_bases: _PathTuple,
    **options: Unpack[_RebindOptions],
) -> tuple[Path | None, JSONRecord | None, Path]:
    """Return (derived_config_path_or_None, derived_payload_or_None, target_exe)."""
    inst_root = Path(str(installation["working_directory"])).resolve(strict=True)
    raw_dd = installation.get("data_dir")
    data_dir = dd.resolve(strict=True) if isinstance(raw_dd, str) and raw_dd and is_real_dir(dd := Path(raw_dd)) else None
    ctx = _RebindCtx(
        inst_root, data_dir, _runtime_roots(installation), orig_bases,
        options.get("resolve_ref", _default_resolve_ref), options["system"],
    )
    target_exe, exe_rebound = _resolve_target_exe(payload, ctx, is_poly=options["is_poly"])
    if exe_rebound:
        _check_rebound_backend(payload, ctx, target_exe)
    include_vision = options.get("include_vision", True)
    rebound_vision, vision_rebound = (
        _rebind_vision(payload, target_exe, ctx.runtime_roots, orig_bases, resolve_ref=ctx.resolve_ref, system=ctx.system)
        if include_vision else (None, False)
    )
    rewritten_args, ep_rebound, arg_vision_stripped = _rewrite_config_args(
        payload, ctx, exe_rebound=exe_rebound, include_vision=include_vision
    )
    discovered_libs = discover_polystrata_lib_dirs(
        installation, target_exe, system=ctx.system, backend=_effective_config_backend(payload, inst_root, target_exe)
    )
    flags = (exe_rebound, vision_rebound, arg_vision_stripped, ep_rebound)
    if not _needs_derived_config(payload, ctx, flags, discovered_libs, options):
        return None, None, target_exe
    derived = _build_derived_payload(payload, installation, ctx, target_exe, rebound_vision, options)
    _apply_derived_libs(derived, payload, installation, target_exe, exe_rebound=exe_rebound, system=ctx.system)
    _populate_derived_fields(derived, payload, ctx, rewritten_args, options)
    return out_dir / "strata-candidate.json", derived, target_exe

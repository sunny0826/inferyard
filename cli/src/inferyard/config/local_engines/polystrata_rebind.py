"""Rebind PolyStrata model JSON configs to the selected installation runtime."""

from __future__ import annotations

from collections.abc import Callable
from pathlib import Path

from inferyard.platforms.local_engines.detect_polystrata import (
    POLYSTRATA_BUILD_JSON_NAMES,
    _is_usable_binary,
    find_polystrata_engine_binaries,
    read_build_backend,
)
from inferyard.platforms.local_engines.strata_layout import resolve_q4_lite_reference
from inferyard.provisioning.preparation_io import PreparationError

from .polystrata_assets import discover_polystrata_lib_dirs
from .polystrata_config import (
    LEGACY_MODEL_PATH_KEYS,
    SAFE_DERIVED_KEYS,
    TOKENIZER_PATH_KEYS,
    is_real_dir,
    resolve_ref as _default_resolve_ref,
    set_arg_value as _default_set_arg_value,
)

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


def _resolve_target_exe(
    payload: dict, inst_root: Path, runtime_roots: tuple[Path, ...], orig_bases: tuple[Path, ...],
    *, is_poly: bool, resolve_ref: Callable[[str, tuple[Path, ...]], Path | None], system: str,
) -> tuple[Path, bool]:
    if isinstance(exe_raw := payload.get("exe"), str) and (trimmed := exe_raw.strip()):
        if trimmed.startswith("component:strata-q4-lite"):
            backend = payload.get("backend")
            component = resolve_q4_lite_reference(
                inst_root, trimmed, system,
                backend.strip().lower() if isinstance(backend, str) and backend.strip() else None,
            )
            if component is not None and _in_roots(component, runtime_roots):
                return component, True
            raise PreparationError("local_engine_polystrata_engine_missing")
        if (resolved_exe := resolve_ref(trimmed, orig_bases)) is not None and _in_roots(resolved_exe, runtime_roots):
            return resolved_exe, False
    candidate = find_polystrata_engine_binaries(inst_root, platform_system=system).get("poly" if is_poly else "strata")
    if candidate is None or not _in_roots(candidate, runtime_roots):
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


def _resolve_expert_profile(
    raw_val: str, orig_bases: tuple[Path, ...], inst_root: Path, data_dir: Path | None,
    *, exe_rebound: bool, resolve_ref: Callable[[str, tuple[Path, ...]], Path | None],
) -> tuple[str, bool]:
    if not (trimmed := raw_val.strip()):
        return raw_val, False
    resolved_ep = resolve_ref(trimmed, orig_bases)
    ep_name = Path(trimmed).name
    inst_ep = next(
        (
            cand for cand_dir in (inst_root / "terminal" / "data", inst_root / "data")
            if not cand_dir.is_symlink() and (cand := cand_dir / ep_name).is_file() and not cand.is_symlink()
        ),
        None,
    )
    if resolved_ep is None:
        return (str(inst_ep.resolve(strict=True)), True) if inst_ep is not None else (raw_val, False)
    in_known = resolved_ep.is_relative_to(inst_root) or (data_dir is not None and resolved_ep.is_relative_to(data_dir))
    if not in_known and exe_rebound and resolved_ep.parent.name == "data" and inst_ep is not None:
        return str(inst_ep.resolve(strict=True)), True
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


def rebind_or_keep_polystrata_config(
    payload: dict, installation: dict, out_dir: Path, orig_bases: tuple[Path, ...], *,
    model_asset: Path, model_flag: str | None, existing_ctx: int | None,
    resolved_context: int, context_size: int | None, json_model_name: str | None,
    resolved_served: str, served_model: str | None, is_poly: bool, system: str,
    safe_keys: tuple[str, ...] = SAFE_DERIVED_KEYS,
    legacy_model_keys: tuple[str, ...] = LEGACY_MODEL_PATH_KEYS,
    tokenizer_keys: tuple[str, ...] = TOKENIZER_PATH_KEYS,
    resolve_ref: Callable[[str, tuple[Path, ...]], Path | None] = _default_resolve_ref,
    set_arg_value: Callable[[list[str], str, str], list[str]] = _default_set_arg_value,
    include_vision: bool = True, managed_log_path: Path | None = None,
) -> tuple[Path | None, dict | None, Path]:
    """Return (derived_config_path_or_None, derived_payload_or_None, target_exe)."""
    inst_root = Path(installation["working_directory"]).resolve(strict=True)
    data_dir = dd.resolve(strict=True) if installation.get("data_dir") and is_real_dir(dd := Path(installation["data_dir"])) else None
    runtime_roots = _runtime_roots(installation)
    target_exe, exe_rebound = _resolve_target_exe(
        payload, inst_root, runtime_roots, orig_bases, is_poly=is_poly, resolve_ref=resolve_ref, system=system
    )
    if exe_rebound and isinstance(payload.get("backend"), str) and payload["backend"].strip():
        src_backend = "hip" if (b := payload["backend"].strip().lower()) == "rocm" else b
        expected_backend = "metal" if system == "Darwin" else read_build_backend(inst_root, engine_dir=target_exe.parent)
        if expected_backend is not None and src_backend != expected_backend:
            raise PreparationError("polystrata_backend_unsupported")
    rebound_vision, vision_rebound = (
        _rebind_vision(payload, target_exe, runtime_roots, orig_bases, resolve_ref=resolve_ref, system=system)
        if include_vision
        else (None, False)
    )
    cwd_mismatch = (
        isinstance(raw_cwd := payload.get("cwd"), str) and bool(raw_cwd.strip())
        and (not is_real_dir(cwd_p := Path(raw_cwd.strip())) or not cwd_p.resolve(strict=True).is_relative_to(inst_root))
    )

    rewritten_args: list[str] | None = None
    ep_rebound = arg_vision_stripped = False
    if isinstance(payload.get("args"), list):
        rewritten_args, ep_rebound = _rewrite_args(
            payload["args"], orig_bases, inst_root, data_dir, exe_rebound=exe_rebound, resolve_ref=resolve_ref
        )
        if not include_vision:
            filtered = [a for a in rewritten_args if a != "--vision" and not a.startswith("--vision=")]
            arg_vision_stripped = len(filtered) != len(rewritten_args)
            rewritten_args = filtered

    vision_stripped = not include_vision and ("vision" in payload or arg_vision_stripped)
    log_rebound = managed_log_path is not None and payload.get("log") != str(managed_log_path)
    discovered_libs = discover_polystrata_lib_dirs(
        installation, target_exe, system=system, backend=_effective_config_backend(payload, inst_root, target_exe)
    )
    win_missing_libs = system == "Windows" and not payload.get("lib_dirs") and bool(discovered_libs)

    if not any((
        context_size is not None and existing_ctx != context_size,
        served_model is not None and served_model != json_model_name,
        exe_rebound, vision_rebound, vision_stripped, log_rebound, cwd_mismatch, ep_rebound, win_missing_libs,
    )):
        return None, None, target_exe

    derived = {k: payload[k] for k in safe_keys if k in payload}
    logical_exe = payload.get("exe")
    derived["exe"] = logical_exe if isinstance(logical_exe, str) and logical_exe.startswith("component:strata-q4-lite") else str(target_exe)
    derived["cwd"], derived["model_name"] = str(inst_root), resolved_served
    if not include_vision:
        derived.pop("vision", None)
    elif rebound_vision is not None:
        derived["vision"] = rebound_vision
    if managed_log_path is not None:
        derived["log"] = str(managed_log_path)
    has_build_meta = any((target_exe.parent / n).is_file() for n in POLYSTRATA_BUILD_JSON_NAMES)
    if (exe_rebound and ("lib_dirs" in derived or has_build_meta or bool(discovered_libs))) or win_missing_libs:
        if (new_libs := _rebind_lib_dirs(payload, discovered_libs, inst_root)) or "lib_dirs" in derived:
            derived["lib_dirs"] = new_libs
    if rewritten_args is not None:
        new_args = set_arg_value(rewritten_args, model_flag, str(model_asset)) if model_flag and model_flag.startswith("--") else list(rewritten_args)
        derived["args"] = set_arg_value(new_args, "--max-ctx" if "--max-ctx" in new_args else "--max-context", str(resolved_context))
    else:
        derived["context"] = resolved_context
    if model_flag and model_flag.startswith("key:"):
        derived[model_flag[4:]] = str(model_asset)
    for key in ("qwen4_mtp", "qwen4_loop", *legacy_model_keys, *tokenizer_keys):
        if isinstance(val := payload.get(key), str) and val.strip() and (resolved := resolve_ref(val.strip(), orig_bases)):
            derived[key] = str(resolved)
            if key in tokenizer_keys and "tokenizer" not in derived:
                derived["tokenizer"] = str(resolved)
    return out_dir / "strata-candidate.json", derived, target_exe

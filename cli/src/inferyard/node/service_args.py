"""Argv flag replacement and structured extra_args merging for managed node services."""

from __future__ import annotations

_REPLACEABLE_SPECS: dict[str, tuple[tuple[tuple[str, ...], str], ...]] = {
    "llama-cpp": (
        (("--n-gpu-layers", "-ngl", "--gpu-layers"), "--n-gpu-layers"),
        (("--threads", "-t"), "--threads"), (("--flash-attn", "-fa"), "-fa"),
        (("--cache-type-k", "-ctk"), "-ctk"), (("--cache-type-v", "-ctv"), "-ctv"),
        (("--parallel", "-np"), "-np"),
    ),
    "vllm": (
        (("--gpu-memory-utilization",), "--gpu-memory-utilization"),
        (("--tensor-parallel-size", "-tp"), "--tensor-parallel-size"),
        (("--kv-cache-dtype",), "--kv-cache-dtype"), (("--max-num-seqs",), "--max-num-seqs"),
    ),
    "mlx-lm": ((("--max-tokens",), "--max-tokens"),),
    "omlx": (
        (("--max-concurrent-requests",), "--max-concurrent-requests"),
        (("--memory-guard",), "--memory-guard"),
        (("--memory-guard-gb",), "--memory-guard-gb"),
        (("--hot-cache-max-size",), "--hot-cache-max-size"),
        (("--paged-ssd-cache-max-size",), "--paged-ssd-cache-max-size"),
        (("--paged-ssd-cache-dir",), "--paged-ssd-cache-dir"),
        (("--base-path",), "--base-path"),
    ),
}


def replace_or_append_flag(
    argv: list[str], names: tuple[str, ...], flag: str, value: str
) -> list[str]:
    """Replace an existing CLI flag in argv[1:] or append flag+value."""
    if not argv:
        return [flag, value]
    head = argv[0]
    rest = argv[1:]
    out: list[str] = []
    replaced = False
    i = 0
    while i < len(rest):
        token = rest[i]
        key = token.split("=", 1)[0]
        if token in names:
            if not replaced:
                out.extend([flag, value])
                replaced = True
            i += 2
            continue
        if "=" in token and key in names:
            if not replaced:
                out.extend([flag, value])
                replaced = True
            i += 1
            continue
        out.append(token)
        i += 1
    if not replaced:
        out.extend([flag, value])
    return [head, *out]


def _is_value_token(tok: str) -> bool:
    return not tok.startswith("-") or (len(tok) >= 2 and tok[1].isdigit())


def merge_extra_service_flags(family: str, argv: list[str], extra_args: list[str]) -> list[str]:
    """Merge extra_args into argv, replacing known single-value engine flags in place."""
    fam = (family or "").strip().lower() or "llama-cpp"
    specs = _REPLACEABLE_SPECS.get(fam, ())
    updated = list(argv)
    passthrough: list[str] = []
    i = 0
    while i < len(extra_args):
        token = extra_args[i]
        replaced = False
        for names, canonical in specs:
            if token in names and i + 1 < len(extra_args) and _is_value_token(extra_args[i + 1]):
                updated = replace_or_append_flag(updated, names, canonical, extra_args[i + 1])
                i += 2
                replaced = True
                break
            if "=" in token and token.split("=", 1)[0] in names:
                val = token.split("=", 1)[1]
                updated = replace_or_append_flag(updated, names, canonical, val)
                i += 1
                replaced = True
                break
        if not replaced:
            passthrough.append(token)
            i += 1
    return [*updated, *passthrough]

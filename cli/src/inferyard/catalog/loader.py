"""Load, validate, cache, and project the unified root models/ catalog."""

from __future__ import annotations

import hashlib
import json
import os
import re
import urllib.error
import urllib.request
from copy import deepcopy
from functools import lru_cache
from importlib.resources import files
from pathlib import Path
from typing import TYPE_CHECKING, TypedDict

from jsonschema import Draft202012Validator

from inferyard.bundles.registry import bundle_names, resolve_bundle_spec
from inferyard.contracts.json_digest import SCORER_VERSION
from inferyard.contracts.schemas_model_catalog import MODEL_CATALOG, MODEL_EVIDENCE

if TYPE_CHECKING:
    from collections.abc import Iterable
    from importlib.resources.abc import Traversable

    from jsonschema.protocols import Validator

    from inferyard.contracts.json_digest import JSONRecord, JSONValue

    type EvidenceMap = dict[str, list[JSONRecord]]


class StarterCatalog(TypedDict):
    schema_version: int
    definition: str
    polystrata_models: list[JSONRecord]
    mlx_models: list[JSONRecord]
    ninfer_models: list[JSONRecord]
    fallback_models: list[JSONRecord]


_PINNED_REV_RE = re.compile(r"^[a-f0-9]{40}$")
_SHA256_RE = re.compile(r"^[a-f0-9]{64}$")
_TRUSTED_HOSTS = ("huggingface.co", "modelscope.cn")
_CACHE_BUNDLE_NAME = "catalog.bundle.json"
_CACHE_META_NAME = "catalog.meta.json"
_OPTIONAL_PROFILE_KEYS = (
    "min_vram_bytes", "max_vram_bytes", "platforms",
    "recommended_args", "cpu_recommended_args", "recommended_args_backends",
)


def _as_dict(value: JSONValue) -> JSONRecord:
    return value if isinstance(value, dict) else {}


def _dict_items(value: JSONValue) -> list[JSONRecord]:
    return [item for item in value if isinstance(item, dict)] if isinstance(value, list) else []


def _parse_evidence_doc(raw_text: str) -> tuple[str, list[JSONRecord]] | None:
    doc = json.loads(raw_text)
    if not isinstance(doc, dict):
        return None
    art_id, entries = str(doc.get("artifact_id") or ""), doc.get("entries")
    if not art_id or not isinstance(entries, list):
        return None
    return art_id, [entry for entry in entries if isinstance(entry, dict)]


def _repo_models_dir() -> Path | None:
    for parent in Path(__file__).resolve().parents:
        candidate = parent / "models"
        if (candidate / "catalog.json").is_file():
            return candidate
    return None


def default_models_dir() -> Path:
    return _repo_models_dir() or (Path.cwd() / "models")


def _cache_dir(explicit: Path | None = None) -> Path:
    if explicit is not None:
        return explicit
    env_dir = os.environ.get("INFERYARD_CATALOG_CACHE_DIR", "").strip()
    if env_dir:
        return Path(env_dir)
    if os.name == "nt":
        base = Path(os.environ.get("LOCALAPPDATA") or Path.home() / "AppData" / "Local")
        return base / "InferYard" / "catalog"
    xdg = os.environ.get("XDG_CACHE_HOME", "").strip()
    return (Path(xdg) if xdg else Path.home() / ".cache") / "inferyard" / "catalog"


def _load_evidence_entries(entries_iter: Iterable[Path | Traversable]) -> EvidenceMap:
    evidence_map: EvidenceMap = {}
    for item in entries_iter:
        if item.name.endswith(".json") and (parsed := _parse_evidence_doc(item.read_text(encoding="utf-8"))):
            evidence_map[parsed[0]] = parsed[1]
    return evidence_map


def _load_packaged_raw() -> tuple[JSONRecord, EvidenceMap]:
    if (repo := _repo_models_dir()) is not None:
        return _load_from_dir(repo)
    pkg_models = files("inferyard").joinpath("data", "models")
    catalog = json.loads(pkg_models.joinpath("catalog.json").read_text(encoding="utf-8"))
    ev_root = pkg_models.joinpath("evidence")
    return catalog, _load_evidence_entries(ev_root.iterdir()) if ev_root.is_dir() else {}


def _load_from_dir(models_dir: Path) -> tuple[JSONRecord, EvidenceMap]:
    catalog_path = models_dir / "catalog.json"
    if not catalog_path.is_file():
        raise FileNotFoundError(f"model catalog not found at {catalog_path}")
    catalog = json.loads(catalog_path.read_text(encoding="utf-8"))
    ev_dir = models_dir / "evidence"
    return catalog, _load_evidence_entries(sorted(ev_dir.glob("*.json"))) if ev_dir.is_dir() else {}


@lru_cache(maxsize=1)
def _suite_major_versions() -> dict[str, str]:
    return {n: str(resolve_bundle_spec(n)[2].get("version") or "").split(".", 1)[0] for n in bundle_names()}


_SUPPORTED_SCORERS = frozenset({SCORER_VERSION, "phase2.v2", "phase2.v1"})


def _load_cached_bundle(cache_root: Path) -> tuple[JSONRecord, EvidenceMap] | None:
    bundle_path = cache_root / _CACHE_BUNDLE_NAME
    if not bundle_path.is_file():
        return None
    try:
        doc = json.loads(bundle_path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return None
    if not isinstance(doc, dict) or not isinstance(doc.get("catalog"), dict):
        return None
    raw_ev = doc.get("evidence")
    ev_map: EvidenceMap = {str(k): _dict_items(v) for k, v in raw_ev.items() if isinstance(v, list)} if isinstance(raw_ev, dict) else {}
    return None if validate_catalog(doc["catalog"], evidence_map=ev_map) else (doc["catalog"], ev_map)


def _is_valid_evidence_entry(entry: JSONRecord) -> bool:
    p, t, s = entry.get("passed"), entry.get("total"), entry.get("speed_tps")
    return isinstance(p, int) and isinstance(t, int) and t > 0 and isinstance(s, (int, float)) and s > 0


def _attach_evidence(catalog: JSONRecord, evidence_map: EvidenceMap, *, source_kind: str) -> JSONRecord:
    out = deepcopy(catalog)
    out["_source_kind"] = source_kind
    for family in _dict_items(out.get("models")):
        fam_verified = False
        for art in _dict_items(family.get("artifacts")):
            ev_entries = list(evidence_map.get(str(art.get("id") or ""), []))
            art["evidence"] = ev_entries
            verified = any(_is_valid_evidence_entry(e) for e in ev_entries)
            art["curation_tier"] = "verified" if verified else "pending"
            fam_verified = fam_verified or verified
        family["curation_tier"] = "verified" if fam_verified else "pending"
    return out


def _build_source_url(src: JSONValue, *, host: str, seg: str, homepage_prefix: str) -> tuple[str, str]:
    if not isinstance(src, dict):
        return "", ""
    repo, rev = str(src.get("repo") or ""), str(src.get("revision") or "")
    if not repo or not rev:
        return "", ""
    path = str(src.get("path") or "")
    suffix = f"/{path}" if path else ""
    return f"https://{host}/{repo}{seg}{rev}{suffix}", f"https://{host}/{homepage_prefix}{repo}"


def artifact_urls(artifact: JSONRecord) -> dict[str, str]:
    """Build pinned HuggingFace and ModelScope URLs from normalized artifact sources."""
    sources = _as_dict(artifact.get("sources"))
    seg = "/tree/" if artifact.get("format", "gguf") == "directory" else "/blob/"
    hf_url, hf_home = _build_source_url(sources.get("hf"), host="huggingface.co", seg=seg, homepage_prefix="")
    ms_url, ms_home = _build_source_url(sources.get("modelscope"), host="modelscope.cn", seg=seg, homepage_prefix="models/")
    homepage = hf_home or ms_home
    if not homepage:
        gguf = _as_dict(_as_dict(sources.get("polystrata")).get("gguf_sources"))
        if hf_repo := str(gguf.get("huggingface_repo") or ""):
            homepage = f"https://huggingface.co/{hf_repo}"
        elif ms_repo := str(gguf.get("modelscope_repo") or ""):
            homepage = f"https://modelscope.cn/models/{ms_repo}"
    return {
        "url": hf_url,
        "mirror_label": "ModelScope" if ms_url else "",
        "mirror_url": ms_url,
        "homepage_url": homepage,
    }


def find_artifact(catalog: JSONRecord, artifact_id: str) -> tuple[JSONRecord, JSONRecord] | None:
    for family in _dict_items(catalog.get("models")):
        for art in _dict_items(family.get("artifacts")):
            if art.get("id") == artifact_id:
                return family, art
    return None


def _strip_derived_fields(catalog: JSONRecord) -> JSONRecord:
    stripped = deepcopy({k: v for k, v in catalog.items() if not k.startswith("_")})
    for fam in _dict_items(stripped.get("models")):
        fam.pop("curation_tier", None)
        for art in _dict_items(fam.get("artifacts")):
            art.pop("evidence", None)
            art.pop("curation_tier", None)
    return stripped


def _collect_schema_errors(validator: Validator, doc: JSONRecord, prefix: str) -> list[str]:
    errors: list[str] = []
    for err in sorted(validator.iter_errors(doc), key=lambda e: list(e.path)):
        loc = ".".join(str(p) for p in err.path) or "<root>"
        errors.append(f"{prefix} schema error at {loc}: {err.message}")
    return errors


def _validate_artifact(art: JSONRecord, seen_artifacts: set[str]) -> list[str]:
    errors: list[str] = []
    aid = str(art.get("id") or "")
    if aid in seen_artifacts:
        errors.append(f"duplicate artifact id: {aid}")
    seen_artifacts.add(aid)

    sources = _as_dict(art.get("sources"))
    for key in ("hf", "modelscope"):
        src = sources.get(key)
        if isinstance(src, dict) and not _PINNED_REV_RE.match(str(src.get("revision") or "")):
            errors.append(f"{aid}.{key}: revision must be 40-char lowercase hex")

    urls = artifact_urls(art)
    for url_key in ("url", "mirror_url"):
        u = urls.get(url_key, "")
        if u and not any(u.startswith(f"https://{host}/") for host in _TRUSTED_HOSTS):
            errors.append(f"{aid}.{url_key}: untrusted host in {u}")
    return errors


def _validate_families(stripped: JSONRecord) -> tuple[set[str], list[str]]:
    errors: list[str] = []
    seen_families: set[str] = set()
    seen_artifacts: set[str] = set()
    for fam in _dict_items(stripped.get("models")):
        fid = str(fam.get("id") or "")
        if fid in seen_families:
            errors.append(f"duplicate family id: {fid}")
        seen_families.add(fid)
        for art in _dict_items(fam.get("artifacts")):
            errors.extend(_validate_artifact(art, seen_artifacts))
    return seen_artifacts, errors


def _validate_evidence_map(evidence_map: EvidenceMap, seen_artifacts: set[str]) -> list[str]:
    errors: list[str] = []
    ev_validator = Draft202012Validator(MODEL_EVIDENCE)
    suite_majors = _suite_major_versions()
    for art_id, entries in sorted(evidence_map.items()):
        if art_id not in seen_artifacts:
            errors.append(f"evidence references unknown artifact_id: {art_id}")
        doc: JSONRecord = {
            "schema_version": 1, "definition": "model-evidence.v1",
            "artifact_id": art_id, "entries": entries,
        }
        errors.extend(_collect_schema_errors(ev_validator, doc, f"evidence[{art_id}]"))
        for i, e in enumerate(entries):
            suite, bver, sver = e.get("suite"), e.get("bundle_version"), e.get("scorer_version")
            if isinstance(suite, str) and suite not in suite_majors:
                errors.append(f"evidence[{art_id}].entries.{i}.suite: unsupported suite {suite!r}")
            elif isinstance(suite, str) and isinstance(bver, str) and bver.split(".", 1)[0] != suite_majors[suite]:
                errors.append(f"evidence[{art_id}].entries.{i}.bundle_version: incompatible version {bver!r}")
            if isinstance(sver, str) and sver not in _SUPPORTED_SCORERS:
                errors.append(f"evidence[{art_id}].entries.{i}.scorer_version: unsupported scorer {sver!r}")
    return errors


def validate_catalog(catalog: JSONRecord, *, evidence_map: EvidenceMap | None = None) -> list[str]:
    """Validate catalog schema, unique IDs, pinned commit SHAs, trusted domains, and evidence refs."""
    stripped = _strip_derived_fields(catalog)
    errors = _collect_schema_errors(Draft202012Validator(MODEL_CATALOG), stripped, "catalog")
    seen_artifacts, family_errors = _validate_families(stripped)
    errors.extend(family_errors)
    if evidence_map is not None:
        errors.extend(_validate_evidence_map(evidence_map, seen_artifacts))
    return errors


def load_catalog(
    *, models_dir: Path | None = None, use_cache: bool = True, cache_dir: Path | None = None,
) -> JSONRecord:
    if models_dir is not None:
        cat, ev = _load_from_dir(models_dir)
        return _attach_evidence(cat, ev, source_kind="dir")
    if use_cache and (cached := _load_cached_bundle(_cache_dir(cache_dir))) is not None:
        return _attach_evidence(cached[0], cached[1], source_kind="cache")
    cat, ev = _load_packaged_raw()
    return _attach_evidence(cat, ev, source_kind="bundled")


def _resolve_legacy_pool(art: JSONRecord, engine: str, pool_names: set[str]) -> str:
    explicit = art.get("legacy_pool")
    if isinstance(explicit, str) and explicit in pool_names:
        return explicit
    if engine in ("strata", "strata-poly"):
        return "polystrata_models"
    if engine in ("mlx-lm", "vllm", "omlx"):
        return "mlx_models"
    return "ninfer_models" if engine == "ninfer" else "fallback_models"


def _project_polystrata_entry(
    entry: JSONRecord, art: JSONRecord, profile: JSONRecord, engine: str,
) -> None:
    ps = _as_dict(_as_dict(art.get("sources")).get("polystrata"))
    sizing = _as_dict(profile.get("polystrata_sizing"))
    entry["family"] = ps.get("family", "")
    entry["size"] = ps.get("size", art.get("quantization", ""))
    entry["engine_core"] = ps.get("engine_core", engine)
    if "platforms" in profile:
        entry["platforms"] = deepcopy(profile["platforms"])
    if "min_vram_bytes" in profile:
        entry["min_vram_bytes"] = profile["min_vram_bytes"]
    entry.update(sizing)
    if "gguf_sources" in ps:
        entry["gguf_sources"] = deepcopy(ps["gguf_sources"])


def _legacy_bench_obj(ev: JSONRecord) -> JSONRecord:
    return {
        "suite": str(ev.get("suite") or "zh-core"),
        "bundle_version": str(ev.get("bundle_version") or ""),
        "scorer_version": str(ev.get("scorer_version") or ""),
        "passed": ev.get("passed"), "total": ev.get("total"),
        "pass_rate": ev.get("pass_rate"), "speed_tps": ev.get("speed_tps"),
        "speed_metric": ev.get("speed_metric"), "peak_mem_bytes": ev.get("peak_mem_bytes"),
        "hardware_label": ev.get("hardware_label", ""),
    }


def _attach_legacy_benchmarks(entry: JSONRecord, art: JSONRecord, pool: str) -> None:
    by_backend: dict[str, JSONRecord] = {}
    for ev in _dict_items(art.get("evidence")):
        raw_backends = ev.get("backends")
        backends = [str(b) for b in raw_backends] if isinstance(raw_backends, list) else []
        bench_obj = _legacy_bench_obj(ev)
        for b in backends:
            by_backend.setdefault(b, bench_obj)
        if backends == ["cpu"]:
            entry.setdefault("cpu_benchmark", bench_obj)
        elif "benchmark" not in entry:
            entry["benchmark"] = bench_obj
            if pool == "fallback_models" and backends != ["metal", "cuda", "hip"]:
                entry["benchmark_backends"] = backends
    if by_backend:
        entry["benchmarks_by_backend"] = by_backend


def _project_legacy_entry(art: JSONRecord, pool_names: set[str]) -> tuple[str, JSONRecord]:
    profiles = _dict_items(art.get("profiles"))
    profile = profiles[0] if profiles else {}
    engine = str(profile.get("engine") or "llama-cpp")
    pool = _resolve_legacy_pool(art, engine, pool_names)
    entry: JSONRecord = {
        "id": art.get("id", ""),
        "title": _as_dict(art.get("title")).get("en", ""),
        "model_format": art.get("format", "gguf"),
        "download_bytes": art.get("download_bytes", 0),
        "quality_rank": profile.get("quality_rank", 0),
    }
    if pool == "polystrata_models":
        _project_polystrata_entry(entry, art, profile, engine)
        return pool, entry
    entry["engine"] = engine
    entry["min_ram_bytes"] = profile.get("min_ram_bytes", 0)
    entry["min_disk_bytes"] = profile.get("min_disk_bytes", 0)
    entry["recommended_context"] = profile.get("recommended_context", 8192)
    for opt_k in _OPTIONAL_PROFILE_KEYS:
        if opt_k in profile:
            entry[opt_k] = deepcopy(profile[opt_k])
    _attach_legacy_benchmarks(entry, art, pool)
    return pool, entry


@lru_cache(maxsize=1)
def load_legacy_starter_catalog() -> StarterCatalog:
    """Project the unified models/ truth source into legacy starter-catalog.v1 buckets."""
    unified = load_catalog(use_cache=False)
    pools: dict[str, list[JSONRecord]] = {
        "polystrata_models": [], "mlx_models": [], "ninfer_models": [], "fallback_models": [],
    }
    pool_names = set(pools)
    for fam in _dict_items(unified.get("models")):
        for art in _dict_items(fam.get("artifacts")):
            pool, entry = _project_legacy_entry(art, pool_names)
            pools[pool].append(entry)
    return {
        "schema_version": 1,
        "definition": "starter-catalog.v1",
        "polystrata_models": pools["polystrata_models"],
        "mlx_models": pools["mlx_models"],
        "ninfer_models": pools["ninfer_models"],
        "fallback_models": pools["fallback_models"],
    }


def clear_catalog_cache() -> None:
    load_legacy_starter_catalog.cache_clear()


def _read_cached_etag(meta_path: Path) -> str:
    if not meta_path.is_file():
        return ""
    try:
        doc = json.loads(meta_path.read_text(encoding="utf-8"))
        return str(doc.get("etag") or "") if isinstance(doc, dict) else ""
    except (OSError, ValueError):
        return ""


def _fetch_remote_bundle(
    url: str, *, etag: str, proxy_origin: str | None, timeout: float, bundle_path: Path,
) -> tuple[bytes, str] | JSONRecord:
    headers = {"Accept": "application/json", "User-Agent": "InferYard-Catalog/1"}
    if etag:
        headers["If-None-Match"] = etag
    req = urllib.request.Request(url, headers=headers)
    handlers: list[urllib.request.BaseHandler] = []
    if proxy_origin:
        handlers.append(urllib.request.ProxyHandler({"http": proxy_origin, "https": proxy_origin}))
    try:
        with urllib.request.build_opener(*handlers).open(req, timeout=timeout) as resp:
            return resp.read(), str(resp.headers.get("ETag", ""))
    except urllib.error.HTTPError as exc:
        if exc.code == 304:
            return {"status": "not_modified", "etag": etag, "cache_path": str(bundle_path)}
        return {"status": "offline_fallback", "error": f"HTTP {exc.code}", "cache_path": str(bundle_path)}
    except (OSError, urllib.error.URLError) as exc:
        return {"status": "offline_fallback", "error": str(exc), "cache_path": str(bundle_path)}


def _validate_remote_bundle(
    raw: bytes, *, expected_sha256: str | None,
) -> tuple[str, JSONRecord] | JSONRecord:
    actual_sha = hashlib.sha256(raw).hexdigest()
    if expected_sha256 and actual_sha != expected_sha256.lower():
        return {"status": "rejected", "error": "sha256_mismatch", "expected": expected_sha256, "actual": actual_sha}
    try:
        doc = json.loads(raw.decode("utf-8"))
    except ValueError as exc:
        return {"status": "rejected", "error": f"invalid_json: {exc}"}
    if not isinstance(doc, dict) or not isinstance(doc.get("catalog"), dict):
        return {"status": "rejected", "error": "missing_catalog_envelope"}
    raw_ev = doc.get("evidence")
    ev_map: EvidenceMap = {str(k): _dict_items(v) for k, v in raw_ev.items()} if isinstance(raw_ev, dict) else {}
    errors = validate_catalog(doc["catalog"], evidence_map=ev_map)
    if errors:
        return {"status": "rejected", "error": "validation_failed", "details": errors[:5]}
    return actual_sha, doc["catalog"]


def refresh_catalog(
    url: str, *, cache_dir: Path | None = None, proxy_origin: str | None = None,
    expected_sha256: str | None = None, timeout: float = 15.0,
) -> JSONRecord:
    """Fetch a remote catalog.bundle.json with ETag, validate schema & SHA-256, and cache atomically."""
    root = _cache_dir(cache_dir)
    meta_path, bundle_path = root / _CACHE_META_NAME, root / _CACHE_BUNDLE_NAME
    fetched = _fetch_remote_bundle(
        url, etag=_read_cached_etag(meta_path), proxy_origin=proxy_origin, timeout=timeout, bundle_path=bundle_path,
    )
    if isinstance(fetched, dict):
        return fetched
    raw, new_etag = fetched
    validated = _validate_remote_bundle(raw, expected_sha256=expected_sha256)
    if isinstance(validated, dict):
        return validated
    actual_sha, catalog_doc = validated
    root.mkdir(parents=True, exist_ok=True)
    tmp_path = root / f"{_CACHE_BUNDLE_NAME}.tmp"
    tmp_path.write_bytes(raw)
    tmp_path.replace(bundle_path)
    meta_path.write_text(json.dumps({"etag": new_etag, "sha256": actual_sha, "url": url}, indent=2), encoding="utf-8")
    clear_catalog_cache()
    return {
        "status": "updated", "etag": new_etag, "sha256": actual_sha,
        "cache_path": str(bundle_path), "family_count": len(_dict_items(catalog_doc.get("models"))),
    }

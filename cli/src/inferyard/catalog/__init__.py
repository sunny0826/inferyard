"""Unified model catalog loading, validation, hardware fit evaluation, and curation pipeline."""

from inferyard.catalog.fit import evaluate_artifact_fit, recommend_catalog
from inferyard.catalog.loader import (
    DEFAULT_CATALOG_BUNDLE_URL,
    artifact_urls,
    clear_catalog_cache,
    default_catalog_url,
    default_models_dir,
    find_artifact,
    load_catalog,
    load_legacy_starter_catalog,
    refresh_catalog,
    validate_catalog,
)

__all__ = [
    "DEFAULT_CATALOG_BUNDLE_URL",
    "artifact_urls",
    "clear_catalog_cache",
    "default_catalog_url",
    "default_models_dir",
    "evaluate_artifact_fit",
    "find_artifact",
    "load_catalog",
    "load_legacy_starter_catalog",
    "recommend_catalog",
    "refresh_catalog",
    "validate_catalog",
]

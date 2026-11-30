"""Read-only, structured candidate presentation for CLI and native callers."""

from inferyard.config.loader import load_config
from inferyard.provisioning.preparation_io import sha256
from inferyard.contracts.validation import json_bytes
from inferyard.platforms.local_engines.assets import assets

from .candidate_batch import build_candidate_description


def describe(request):
    config = load_config(request.candidate).config.to_dict()
    if config.get("definition") != "local-engine-config.v1":
        from .description_legacy import describe as describe_legacy

        return describe_legacy(config)
    runtime, _, _ = assets(config)
    return build_candidate_description(
        config, runtime, sha256(json_bytes(runtime["installation"]))
    )

"""Credential hygiene for PolyStrata JSON configs."""

from inferyard.contracts.local_environment import (
    _SECRET_KEY_PATTERN,
    has_embedded_url_credentials,
)
from inferyard.provisioning.preparation_io import PreparationError


def _has_secret_mapping(mapping: dict) -> bool:
    for key, val in mapping.items():
        upper = str(key).upper()
        text_val = str(val)
        if (
            (_SECRET_KEY_PATTERN.search(upper) is not None or "AUTHORIZATION" in upper)
            and text_val.strip()
        ) or has_embedded_url_credentials(text_val):
            return True
    return False


def check_no_plaintext_credentials(payload: dict) -> None:
    """Reject plaintext credentials in PolyStrata JSON configs (use env vars instead)."""
    api_key = payload.get("api_key")
    if isinstance(api_key, str) and api_key.strip():
        raise PreparationError("polystrata_plaintext_credential_rejected")
    if api_key not in (None, ""):
        raise PreparationError("polystrata_plaintext_credential_rejected")
    args = payload.get("args")
    if isinstance(args, list):
        for item in args:
            if isinstance(item, str) and item.split("=", 1)[0].lower() in (
                "--api-key",
                "--api-key-file",
                "--token",
                "--hf-token",
            ):
                raise PreparationError("polystrata_plaintext_credential_rejected")
    env = payload.get("env")
    if isinstance(env, dict) and _has_secret_mapping(env):
        raise PreparationError("polystrata_plaintext_credential_rejected")
    for mcp_key in ("mcp_servers", "mcpServers"):
        mcp = payload.get(mcp_key)
        if isinstance(mcp, dict):
            for entry in mcp.values():
                if not isinstance(entry, dict):
                    continue
                for subkey in ("headers", "env"):
                    sub = entry.get(subkey)
                    if isinstance(sub, dict) and _has_secret_mapping(sub):
                        raise PreparationError("polystrata_plaintext_credential_rejected")

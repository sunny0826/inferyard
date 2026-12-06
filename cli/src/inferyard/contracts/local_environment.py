"""Pure rules for declared root and subprocess environments, live and offline."""

import re
from pathlib import PurePosixPath, PureWindowsPath

from inferyard.contracts.json_digest import require_contract

_ENV_NAME = re.compile(r"^[A-Za-z_][A-Za-z0-9_]*\Z")
_SECRET_KEY_PATTERN = re.compile(
    r"(?:PASSWORD|PASSWD|SECRET|API_?KEY|ACCESS_KEY|PRIVATE_KEY|AUTH_KEY|BEARER|MYSQL_PWD)|(?:^|_)TOKEN(?:$|_)"
)
_URL_AUTHORITY_PATTERN = re.compile(r'[A-Za-z][A-Za-z0-9+.-]*://([^\s/?#"]+)')


def has_embedded_url_credentials(value: str) -> bool:
    return any("@" in m.group(1) for m in _URL_AUTHORITY_PATTERN.finditer(value))


def parse_absolute_path(value: str) -> PurePosixPath | PureWindowsPath | None:
    if not isinstance(value, str) or not value:
        return None
    if value.startswith("/"):
        p = PurePosixPath(value)
        return p if p.is_absolute() and str(p) == value and ".." not in p.parts else None
    w = PureWindowsPath(value)
    return w if w.is_absolute() and bool(w.drive) and ".." not in w.parts else None


def is_absolute_path(value: str) -> bool:
    return parse_absolute_path(value) is not None


def _validate_env_map(environment):
    require_contract(isinstance(environment, dict), "installation.environment", "invalid declared process environment")
    for k, v in environment.items():
        require_contract(
            isinstance(k, str) and _ENV_NAME.fullmatch(k) is not None and isinstance(v, str) and "\x00" not in v,
            "installation.environment", "invalid declared process environment",
        )
        require_contract(
            not ((_SECRET_KEY_PATTERN.search(k.upper()) is not None and v.strip()) or has_embedded_url_credentials(v)),
            "installation.environment", "plaintext credentials are not allowed in declared process environment",
        )
    if "PROMETHEUS_MULTIPROC_DIR" in environment:
        require_contract(is_absolute_path(environment["PROMETHEUS_MULTIPROC_DIR"]), "installation.environment", "invalid declared process environment")


def validate_root_environment(family, environment, working_directory):
    _ = family, working_directory
    _validate_env_map(environment)


def validate_installation_environment(declaration):
    root = declaration["environment"]
    validate_root_environment(declaration["family"], root, declaration["working_directory"])
    worker = declaration.get("worker_environment", root)
    if "worker_environment" in declaration:
        _validate_env_map(worker)
    return worker

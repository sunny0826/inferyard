"""Select the single upstream Strata run config accepted by local model inputs."""

from pathlib import Path


def select_polystrata_config(model_input: Path) -> Path | None:
    if model_input.is_file():
        return (
            model_input.resolve(strict=True)
            if model_input.suffix.lower() == ".json"
            else None
        )
    if not model_input.is_dir():
        return None
    matches = sorted(
        path
        for path in model_input.iterdir()
        if path.is_file() and path.name.startswith("strata") and path.suffix.lower() == ".json"
    )
    return matches[0].resolve(strict=True) if len(matches) == 1 else None

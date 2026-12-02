"""Load a frozen matrix plan and expand it into ordered, uniquely named trials."""

from __future__ import annotations

from dataclasses import dataclass
from pathlib import Path

from inferyard.contracts.validation import strict_json_loads, validate_document
from inferyard.errors import ContractError
from inferyard.node.service_probe import sanitize_extra_args


@dataclass(frozen=True, slots=True)
class Trial:
    trial_id: str
    group: str
    engine: dict
    model: dict
    context_size: int
    variant: str
    extra_args: tuple[str, ...]
    gpu_layers: int | None
    min_speed_tps: float | None
    preflight: dict

    @property
    def pair_key(self) -> str:
        """Smoke gate identity: one engine binary with one model file."""
        return f"{self.engine['path']}\n{self.model['path']}"


def load_plan(path: Path) -> dict:
    return check_plan(strict_json_loads(path.read_text(encoding="utf-8")))


def check_plan(plan) -> dict:
    validate_document("matrix_plan", plan)
    groups = [group["id"] for group in plan["groups"]]
    if len(set(groups)) != len(groups):
        raise ContractError("matrix_plan.groups", "group ids must be unique")
    for group in plan["groups"]:
        labels = [variant["label"] for variant in group.get("variants", ())]
        if len(set(labels)) != len(labels):
            raise ContractError("matrix_plan.groups.variants", "variant labels must be unique")
        for variant in group.get("variants", ()):
            # Reject before anything is persisted; credentials and bind flags never reach disk.
            try:
                sanitize_extra_args(variant["args"], lan_access=False)
            except ValueError as exc:
                raise ContractError("matrix_plan.groups.variants.args", str(exc)) from None
    return plan


def expand(plan: dict) -> list[Trial]:
    """Group order, then engine, model, context size and variant; ids stay stable on resume."""
    base_preflight = plan.get("preflight", {})
    trials: list[Trial] = []
    for group in plan["groups"]:
        variants = group.get("variants") or [{"label": "default", "args": []}]
        preflight = {**base_preflight, **group.get("preflight", {})}
        for ei, engine in enumerate(group["engines"]):
            for mi, model in enumerate(group["models"]):
                for context in group["context_sizes"]:
                    for variant in variants:
                        trials.append(
                            Trial(
                                trial_id=(
                                    f"{group['id']}--e{ei}m{mi}--c{context}--{variant['label']}"
                                ),
                                group=group["id"],
                                engine=engine,
                                model=model,
                                context_size=context,
                                variant=variant["label"],
                                extra_args=tuple(variant["args"]),
                                gpu_layers=group.get("gpu_layers"),
                                min_speed_tps=group.get("min_speed_tps"),
                                preflight=preflight,
                            )
                        )
    ids = [trial.trial_id for trial in trials]
    if len(set(ids)) != len(ids):
        raise ContractError("matrix_plan.groups", "context sizes must be unique within a group")
    return trials

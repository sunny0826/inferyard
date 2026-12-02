"""Apply the frozen benchmark recipe after platform recommendation refresh."""

from copy import deepcopy

from inferyard.contracts.context_speed_profile import CASES, GENERATION
from inferyard.provisioning.preparation_io import PreparationError
from inferyard.platforms.startup_arguments import replace_arguments


def apply_recipe(config, metadata, context):
    maximum = metadata.get(str(metadata.get("general.architecture")) + ".context_length")
    if type(context) is not int or context not in CASES:
        raise PreparationError("context_unsupported")
    if type(maximum) is not int or maximum <= 0:
        raise PreparationError("model_context_unsupported")
    if maximum < context:
        raise PreparationError(
            "model_context_unsupported",
            details={"requested_context_size": context, "max_context_size": maximum},
        )
    config["conditions"].update(context_size=context, slots=1, cache_policy="disabled")
    config["generation"] = deepcopy(GENERATION)
    config["execution"].update(
        repeats=1, concurrency=1, warmup_count=0, order="fixed", require_fresh_process=False
    )
    config["engine"]["startup_args"] = replace_arguments(
        config["engine"]["startup_args"], {"-c": str(context), "--ctx-size": str(context)}
    )

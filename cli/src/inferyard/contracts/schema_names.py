"""Static schema name inventory so CLI parser construction avoids importing all schema modules."""

SCHEMA_NAMES: tuple[str, ...] = (
    "analysis", "bundle", "closed_concurrency", "config", "config_input", "context_speed_result",
    "engine_check", "event", "experiment", "inputs", "local_engine_installation", "manifest",
    "matrix_plan", "matrix_summary", "memory_check", "metric_definition", "metric_observation",
    "model_catalog", "native_tools", "observation_record", "plan", "prepared_request", "run", "sample", "score",
    "selection", "serve_plan", "service_discovery", "studio_report", "summary",
    "total_observer_control",
)

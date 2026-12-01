"""Per-process GPU memory samples attributed to the bound service process tree."""

from copy import deepcopy

from inferyard.contracts.schemas_common import VERSION, enum
from inferyard.contracts.schemas_memory import MEMORY_SAMPLE
from inferyard.errors import ContractError

GPU_MEMORY_SAMPLE = deepcopy(MEMORY_SAMPLE)
GPU_MEMORY_SAMPLE["properties"].update(
    {
        "schema_version": VERSION,
        "collector": enum("nvidia-gpu-memory.v1"),
        "metric_name": enum("service_gpu_memory"),
        "source": enum("nvidia-smi:query-compute-apps:used_memory"),
    }
)
GPU_MEMORY_SAMPLE["required"] = list(GPU_MEMORY_SAMPLE["properties"])


def validate_gpu_memory_sample(data):
    if data["server_pid"] is None or data["process_start_ticks"] is None:
        raise ContractError("sample.server_pid", "GPU memory requires process identity")

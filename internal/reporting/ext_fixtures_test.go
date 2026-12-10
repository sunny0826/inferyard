package reporting

const pyFixtureCommonPart = `
import json, sys
from copy import deepcopy
from pathlib import Path

from inferyard import SCHEMA_VERSION
from inferyard._io import sha256_bytes
from inferyard.analysis.ledger import read_trial
from inferyard.analysis.scoring import ScoringContext, score_case
from inferyard.bundles.registry import bundle_bytes
from inferyard.config.loader import load_config
from inferyard.config.planning import DEFAULT_DEFINITION_VERSIONS, FIXED_SERIAL_EXECUTION, compile_plan
from inferyard.contracts.engine_profiles import PRISM_BUILD
from inferyard.contracts.engine_timing import capture_timings
from inferyard.contracts.json_digest import digest
from inferyard.contracts.validation import json_bytes
from inferyard.evidence.journal import TrialJournal
from inferyard.evidence.storage import atomic_bytes, sha256_file
from inferyard.extensions.extension_evidence import ExtensionJournal, reduce_packet, save_packet
from inferyard.extensions.total_control_runtime import formal_requests_from_events, projected_arm_requests
from inferyard.extensions.total_observer_control import COVERAGE
from inferyard.platforms.boundary_observer import boundary_contract
from inferyard.platforms.environment_observer import observer_contract
from inferyard.provenance import tool_source_hash
from inferyard.runtime.overhead_binding import ORDER, assess_overhead, freeze_protocol
from inferyard.runtime.overhead_runner import request_projection

base = Path(sys.argv[1])
BOOT_ID = "boot-parity-001"
CLOCK_ID = BOOT_ID + ":CLOCK_MONOTONIC"
ENV_SNAP = {
    "platform": "Linux", "architecture": "x86_64", "kernel": "6.8.0-parity",
    "os_release": {"ID": "parity", "VERSION_ID": "1"}, "cpu_flags": ["avx2"],
    "scaling_driver": "acpi-cpufreq", "cpu_model": "Parity CPU", "logical_cpus": 4,
    "memory_total_bytes": 16 * 1024**3, "ac_online": True, "profile": "balanced",
    "governor": "powersave", "epp": "balance_performance",
    "swap_pages": {"pswpin": 0, "pswpout": 0},
    "cpu_policies": {
        "source": "linux.sysfs.cpufreq.policy.v1",
        "online_cpus": [0, 1, 2, 3],
        "policies": [{
            "policy_id": "policy0", "affected_cpus": [0, 1, 2, 3], "related_cpus": [0, 1, 2, 3],
            "scaling_driver": "acpi-cpufreq", "scaling_governor": "powersave",
            "energy_performance_preference": "balance_performance",
            "scaling_min_freq": 2000000, "scaling_max_freq": 4000000,
        }],
    },
}

closed_spec = {
    "schema_version": 3, "definition": "closed_concurrency.v1", "case_ids": ["a", "b", "c", "d"],
    "concurrency": 2, "server_slots": 4, "timeout_seconds": 1, "drain_timeout_seconds": 0.1,
    "max_wall_seconds": 3, "latency_limit_ms": 100, "require_quality": True,
    "max_dispatch_delay_ns": 1_000_000_000, "max_client_cpu_fraction": 0.5,
}
closed_rows = [
    dict(case_id=c, request_id=c, slot_id=i % 2, send_ns=1 + i // 2 * 100, end_ns=101 + i // 2 * 100,
         drain_end_ns=101 + i // 2 * 100, state="completed", protocol_complete=True,
         quality_pass=i != 3, idle_confirmed=True, dispatch_delay_ns=1)
    for i, c in enumerate(closed_spec["case_ids"])
]
ext_closed, _ = save_packet(base / "ext_closed", {"spec": closed_spec, "rows": closed_rows, "evidence_kind": "fixture"})

cond_pkt = {
    "spec": {"definition": "conditional_events.v1", "clock_id": "clk-1"},
    "evidence_kind": "fixture",
    "rows": [
        {"kind": "tokens", "source_semantics": "verified_per_token_events", "usage_tokens": 3, "events": [
            {"token_index": 0, "token_id": 10, "clock_id": "clk-1", "monotonic_ns": 1_000_000},
            {"token_index": 1, "token_id": 11, "clock_id": "clk-1", "monotonic_ns": 2_000_000},
            {"token_index": 2, "token_id": 12, "clock_id": "clk-1", "monotonic_ns": 4_500_000},
        ]},
        {"kind": "queue", "source_semantics": "verified_server_queue_events", "events": [
            {"event": "enqueued", "request_id": "r1", "clock_id": "clk-1", "monotonic_ns": 10_000_000},
            {"event": "execution_started", "request_id": "r1", "clock_id": "clk-1", "monotonic_ns": 13_000_000},
        ]},
        {"kind": "startup", "source_semantics": "verified_process_lifecycle_events", "start_kind": "cold_process", "os_cache_state": "cold", "events": [
            {"event": "process_started", "pid": 42, "process_start_ticks": 99, "clock_id": "clk-1", "monotonic_ns": 1_000_000_000},
            {"event": "ready", "pid": 42, "process_start_ticks": 99, "clock_id": "clk-1", "monotonic_ns": 2_000_000_000},
            {"event": "first_valid_answer", "pid": 42, "process_start_ticks": 99, "protocol_complete": True, "clock_id": "clk-1", "monotonic_ns": 2_500_000_000},
        ]},
        {"kind": "tokens", "source_semantics": "chunk_only"},
    ],
}
ext_cond, _ = save_packet(base / "ext_cond", cond_pkt)

nt_cases = [
    {"case_id": "t-add", "prompt": "add 2+3", "expected_tool": "add", "expected_arguments": {"a": 2, "b": 3}, "expected_final": "5"},
    {"case_id": "t-look", "prompt": "lookup alpha", "expected_tool": "lookup", "expected_arguments": {"key": "alpha"}, "expected_final": "北京"},
]
nt_spec = {
    "schema_version": 3, "definition": "native_tools.v1", "cases": nt_cases,
    "timeout_seconds": 10, "max_calls": 4, "max_rounds": 4, "track": "reviewed_formal",
    "content_review_sha256": digest(nt_cases),
}
def make_nt_row(cid, tool, args, res, final):
    r1 = {"choices": [{"index": 0, "finish_reason": "tool_calls", "message": {
        "role": "assistant", "content": None,
        "tool_calls": [{"id": "c1", "type": "function", "function": {"name": tool, "arguments": json.dumps(args)}}],
    }}], "usage": {"prompt_tokens": 5, "completion_tokens": 4}}
    r2 = {"choices": [{"index": 0, "finish_reason": "stop", "message": {"role": "assistant", "content": final}}], "usage": {"prompt_tokens": 9, "completion_tokens": 2}}
    return {
        "case_id": cid, "state": "completed", "error": None, "replies": [r1, r2],
        "executions": [{"tool_call_id": "c1", "name": tool, "arguments": args, "result": res}],
        "checks": {"selection": True, "arguments": True, "execution": True, "final_answer": True, "all_pass": True},
    }
nt_rows = [make_nt_row("t-add", "add", {"a": 2, "b": 3}, 5, "5"), make_nt_row("t-look", "lookup", {"key": "alpha"}, "北京", "北京")]
ext_nt, _ = save_packet(base / "ext_nt", {"spec": nt_spec, "rows": nt_rows, "evidence_kind": "fixture"})

v1_store = ExtensionJournal(base / "ext_v1")
v1_pkt = {"spec": closed_spec, "rows": closed_rows, "evidence_kind": "fixture"}
v1_store.snapshot("run.json", {"kind": "extension_packet.v1", "origin": "offline_fixture", "tool_source_sha256": tool_source_hash(), "evidence_kind": "fixture"})
v1_store.snapshot("packet.json", v1_pkt)
v1_store.snapshot("summary.json", reduce_packet(v1_pkt))
v1_store.seal()
v1_store.close()
ext_v1 = v1_store.path
`

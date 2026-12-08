"""Regression tests for single-run serial runtime overhead & jitter fixes."""

from __future__ import annotations

import asyncio
import json
import os
import threading
import time
from pathlib import Path
from types import SimpleNamespace

import pytest

from inferyard.errors import PreflightError
from inferyard.platforms import engine_fit_lmstudio as lms
from inferyard.runtime import trial_runner


class _FakeLock:
    fd = 1
    state = None

    def __enter__(self):
        return self

    def __exit__(self, *args):
        return False

    def dirty(self, *args, **kwargs):
        pass

    def clean(self):
        pass


class _FakeSampler:
    def __init__(self, store, cfg):
        pass

    def use_start_environment(self, env):
        pass

    def set_phase(self, *args):
        pass

    async def run(self):
        await asyncio.sleep(60)

    def stop(self):
        pass


def test_lmstudio_cli_hash_caches_unchanged_and_detects_tampering(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    cli = tmp_path / "lms"
    cli.write_bytes(b"#!/bin/sh\necho ok\n")
    cli.chmod(0o755)

    lms._CLI_HASH_CACHE.clear()
    calls = 0
    from inferyard.platforms import engine_fit

    orig = engine_fit.stable_file_digest

    def _counting(path: Path):
        nonlocal calls
        calls += 1
        return orig(path)

    monkeypatch.setattr(engine_fit, "stable_file_digest", _counting)
    d1 = lms._cli_hash(cli)
    d2 = lms._cli_hash(cli)
    assert d1 == d2
    assert calls == 1

    # Tampering changes file size/mtime and must invalidate cache and return new digest.
    cli.write_bytes(b"#!/bin/sh\necho tampered-binary-content\n")
    d3 = lms._cli_hash(cli)
    assert d3 != d1
    assert calls == 2


def test_lmstudio_observe_runs_link_and_ps_in_parallel_preserving_link_precedence(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    cli = tmp_path / "lms"
    cli.write_bytes(b"#!/bin/sh\necho ok\n")
    cli.chmod(0o755)
    models_root = tmp_path / "models"
    models_root.mkdir()
    model = models_root / "m.gguf"
    model.write_bytes(b"gguf")

    lms._CLI_HASH_CACHE.clear()
    observer = {
        "kind": "lms",
        "path": str(cli.resolve()),
        "sha256": lms._cli_hash(cli),
        "models_root": str(models_root.resolve()),
        "instance_id": "m",
    }

    barrier = threading.Barrier(2, timeout=2.0)

    def _fake_run(cmd, *, deadline=None):
        barrier.wait()
        if "link" in cmd:
            return {"issues": ["deviceDisabled"]}
        return [
            {
                "type": "llm",
                "format": "gguf",
                "identifier": "m",
                "deviceIdentifier": None,
                "path": "m.gguf",
                "status": "idle",
                "queued": 0,
            }
        ]

    monkeypatch.setattr(lms, "_run", _fake_run)
    res = lms.observe(observer, "127.0.0.1", 1234, model)
    assert res == {"status": "idle", "queued": 0}

    # Link error must take precedence over malformed ps payload.
    def _bad_link_and_bad_ps(cmd, *, deadline=None):
        if "link" in cmd:
            return {"issues": []}
        return []

    monkeypatch.setattr(lms, "_run", _bad_link_and_bad_ps)
    with pytest.raises(PreflightError, match="engine_fit_lms_link_not_disabled"):
        lms.observe(observer, "127.0.0.1", 1234, model)


def test_single_prism_guard_fast_path_skips_full_verify_process_per_request(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Single Prism runs with preflight_prism_bound must honor service=False per request."""
    from inferyard.platforms.identity import hash_file
    from inferyard.runtime.runner import Dependencies, _guard as default_guard
    from inferyard.runtime.trial_lifecycle import SingleProfile

    watched = tmp_path / "watched.bin"
    watched.write_bytes(b"v1")
    file_id = hash_file(watched)

    config = {
        "schema_version": 3,
        "engine": {"adapter": "prism_llama_server_v1", "backend": "metal", "binary_path": str(watched), "startup_args": []},
        "model": {"display_name": "m", "path": str(watched), "template_path": str(watched)},
        "endpoint": {"url": "http://127.0.0.1:8080", "server_pid": os.getpid(), "process_start_ticks": 100},
        "generation": {"max_tokens": 16, "temperature": 0.0, "seed_support": "fixed", "reasoning_mode": "off"},
        "conditions": {"threads": 4, "threads_batch": 4, "cache_policy": "disabled"},
        "execution": {
            "timeout_seconds": 30, "warmup_count": 0, "warmup_prompt": "hi",
            "probe_prompt": "hi", "idle_wait_seconds": 5,
        },
        "telemetry": {"interval_ms": 500, "baseline_seconds": 0},
        "output": {"root": str(tmp_path / "out")},
    }
    bundle = {
        "bundle_id": "test-bundle", "version": "1.0.0", "task_protocol": "quality",
        "answer_policy": {"instruction_newlines": "crlf_to_lf", "strip_line_edges": True, "ignore_empty_lines": True, "unicode_normalization": "none", "reasoning": "separate_channel_excluded_content_unchanged"},
        "cases": [
            {"case_id": "c1", "category": "qa", "prompt": "p1", "reference_answer": "a1", "rules": {"answers": ["a1"]}},
            {"case_id": "c2", "category": "qa", "prompt": "p2", "reference_answer": "a2", "rules": {"answers": ["a2"]}},
        ],
    }

    verify_calls = 0

    def _counting_verify_process(*args, **kwargs):
        nonlocal verify_calls
        verify_calls += 1

    # Patch the original verify_process referenced by runner._guard and trial_runner.
    from inferyard.platforms import identity as identity_mod
    from inferyard.runtime import runner as runner_mod

    monkeypatch.setattr(identity_mod, "verify_process", _counting_verify_process)
    monkeypatch.setattr(runner_mod, "verify_process", _counting_verify_process)
    monkeypatch.setattr(trial_runner, "process_start_ticks", lambda pid: 100)

    def _fake_preflight(cfg, *, diagnostic=False, environment_policy=None):
        return (
            {
                "origin": "http://127.0.0.1:8080",
                "process": {"pid": os.getpid(), "start_ticks": 100},
                "environment": {"ac_online": True},
            },
            [file_id, file_id],
        )

    monkeypatch.setattr(trial_runner, "static_preflight", _fake_preflight)

    class _FakeAdapter:
        observation_mode = "slots"
        capability_evidence = None

        def __init__(self, origin, *, secret=None):
            self.origin = origin
            self.last_state = None
            self.capture_arrivals = False

        async def wait_idle(self, seconds, *, observe=None):
            return True

        async def verify_properties(self, cfg):
            return {"ok": True}

        async def token_budget(self, cfg, prompt):
            return {"input_tokens": 4}

        async def generate(self, body, timeout, emit, **kwargs):
            now = time.monotonic_ns()
            self.last_state = SimpleNamespace(redacted=False)
            return {
                "execution_state": "completed", "content": "a1", "reasoning": "",
                "raw_finish_reason": "stop", "t_terminal_ns": now,
                "prompt_tokens": 4, "completion_tokens": 2,
            }

        async def close(self):
            pass

    class _FakeStore:
        run_id = "r1"
        kind = "run"
        selected = ["c1", "c2"]
        scorer_sha256 = "s" * 64
        redactor = SimpleNamespace(secrets=[], contains_secret=lambda *_: False)
        path = tmp_path / "run"

        def __init__(self):
            self.path.mkdir(parents=True, exist_ok=True)

        def observe(self, *args, **kwargs):
            pass

        def has_observation(self, *args, **kwargs):
            return True

        def prepare_request(self, *args, **kwargs):
            pass

        def event(self, *args, **kwargs):
            pass

        def seal(self, *args, **kwargs):
            pass

    store = _FakeStore()
    loaded = SimpleNamespace(
        config=SimpleNamespace(to_dict=lambda: config, to_bytes=lambda: json.dumps(config).encode()),
        bundle=SimpleNamespace(to_dict=lambda: bundle, to_bytes=lambda: json.dumps(bundle).encode()),
    )
    plan = {"experiment": {"budget": {"min_disk_bytes": 0, "min_available_memory_bytes": 0}}, "trials": [{"trial_id": "t1"}]}

    async def _fake_finish_trial(*args, **kwargs):
        return args[6], args[7]

    monkeypatch.setattr(trial_runner, "read_trial", lambda path: {"summary": {"ok": True}})
    monkeypatch.setattr("inferyard.runtime.local_host.record_reuse", lambda *a, **kw: None)
    monkeypatch.setattr(trial_runner, "finish_trial", _fake_finish_trial)

    deps = Dependencies(
        preflight=_fake_preflight,
        adapter=_FakeAdapter,
        lock=_FakeLock,
        sampler=_FakeSampler,
        guard=default_guard,
        scorer=lambda case, ans, pol: {
            "category": case["category"], "scorer_sha256": "s" * 64, "quality_state": "pass",
        },
        environment=lambda: {"ac_online": True},
    )
    monkeypatch.setattr("inferyard.runtime.request_execution.validate_document", lambda *a, **kw: None)

    code, outcome, _ = asyncio.run(
        trial_runner.run_trial(
            plan, "t1", loaded, tmp_path / "out",
            dependencies=deps,
            profile=SingleProfile(
                store=store, kind="run", secret=None, started_at=time.monotonic(),
                allowed_seconds=5.0, review=lambda *_: None,
            ),
        )
    )
    assert code == 0, outcome
    # End-of-trial guard calls verify_process once (service=True); per-request guards take the fast path.
    assert verify_calls == 1

    # Mutating a bound identity file must still be caught on the fast path.
    watched.write_bytes(b"v2-changed")
    code2, outcome2, _ = asyncio.run(
        trial_runner.run_trial(
            plan, "t1", loaded, tmp_path / "out",
            dependencies=deps,
            profile=SingleProfile(
                store=store, kind="run", secret=None, started_at=time.monotonic(),
                allowed_seconds=5.0, review=lambda *_: None,
            ),
        )
    )
    assert code2 == 2 and outcome2["reason"] == "identity_file_changed"


def test_normal_completion_drains_inflight_periodic_safety_violation(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    """Normal trial finalization must await an in-flight periodic safety check instead of dropping a violation."""
    from inferyard.platforms.identity import hash_file
    from inferyard.runtime.safety import SafetyGuard
    from inferyard.runtime.trial_lifecycle import SingleProfile

    watched = tmp_path / "watched.bin"
    watched.write_bytes(b"v1")
    file_id = hash_file(watched)

    started = threading.Event()
    release = threading.Event()
    periodic_checks = 0

    class _BlockingExternal:
        def __init__(self) -> None:
            self.previous = (100, 50, 10)

        def sample(self) -> float:
            nonlocal periodic_checks
            periodic_checks += 1
            started.set()
            assert release.wait(timeout=2.0)
            return 95.0  # exceeds max_external_cpu_percent=50.0

    class _DummySensors:
        sources = [{"metric_name": "temperature"}]

        def collect(self, *args):
            return [{"value": 42}]

        def metadata(self):
            return {}

    def _make_safety(policy, cfg, env):
        g = SafetyGuard(policy, cfg, env, sensors=_DummySensors())
        g.external = _BlockingExternal()
        return g

    config = {
        "schema_version": 3,
        "definition": "local-engine-config.v1",
        "engine": {"adapter": "local_openai_v1", "backend": "metal", "family": "llama-cpp", "served_model": "m", "binary_path": str(watched), "startup_args": []},
        "model": {"display_name": "m", "path": str(watched)},
        "endpoint": {"url": "http://127.0.0.1:8080", "server_pid": os.getpid(), "process_start_ticks": 100},
        "generation": {"max_tokens": 16, "temperature": 0.0, "seed_support": "fixed", "reasoning_mode": "off"},
        "conditions": {"cache_policy": "unknown"},
        "execution": {
            "timeout_seconds": 30, "warmup_count": 0, "warmup_prompt": "hi",
            "probe_prompt": "hi", "idle_wait_seconds": 5,
        },
        "safety": {"interval_seconds": 0.005, "check_environment": False, "max_external_cpu_percent": 50.0},
        "telemetry": {"interval_ms": 500, "baseline_seconds": 0},
        "output": {"root": str(tmp_path / "out")},
    }
    bundle = {
        "bundle_id": "test-bundle", "version": "1.0.0", "task_protocol": "quality",
        "answer_policy": {"instruction_newlines": "crlf_to_lf", "strip_line_edges": True, "ignore_empty_lines": True, "unicode_normalization": "none", "reasoning": "separate_channel_excluded_content_unchanged"},
        "cases": [{"case_id": "c1", "category": "qa", "prompt": "p1", "reference_answer": "a1", "rules": {"answers": ["a1"]}}],
    }

    class _FakeAdapter:
        observation_mode = "native"
        local_profile = True
        queue_ready = True
        native_uncertain = False
        capability_evidence = {"family": "llama-cpp"}

        def __init__(self, origin, *, secret=None):
            self.origin = origin
            self.last_state = None
            self.capture_arrivals = False

        async def wait_ready(self, seconds, *, observe=None):
            return True

        async def verify_properties(self, cfg):
            return {"ok": True}

        async def token_budget(self, cfg, prompt):
            return {"input_tokens": 4}

        async def generate(self, body, timeout, emit, **kwargs):
            # Ensure periodic safety check is in flight when the sole formal request completes.
            while not started.is_set():
                await asyncio.sleep(0.002)
            now = time.monotonic_ns()
            self.last_state = SimpleNamespace(redacted=False, done=True, finish_reason="stop", request_id="req-1")
            # Schedule release on an independent timer (simulating OS call completion) so _finalize() awaits it.
            threading.Timer(0.02, release.set).start()
            return {
                "execution_state": "completed", "content": "a1", "reasoning": "",
                "raw_finish_reason": "stop", "t_terminal_ns": now,
                "prompt_tokens": 4, "completion_tokens": 2,
            }

        async def verify_service(self, seconds):
            pass

        async def close(self):
            pass

    class _FakeStore:
        run_id = "r-drain"
        clock_id = "monotonic"
        kind = "run"
        selected = ["c1"]
        scorer_sha256 = "s" * 64
        redactor = SimpleNamespace(secrets=[], contains_secret=lambda *_: False)
        path = tmp_path / "run-drain"

        def __init__(self):
            self.path.mkdir(parents=True, exist_ok=True)
            self.safety_rows: list[dict] = []

        def observe(self, *args, **kwargs):
            pass

        def observation(self, name, payload):
            if name == "safety-checks.jsonl":
                self.safety_rows.append(payload)

        def has_observation(self, *args, **kwargs):
            return True

        def prepare_request(self, *args, **kwargs):
            pass

        def event(self, *args, **kwargs):
            pass

        def seal(self, *args, **kwargs):
            pass

    store = _FakeStore()
    loaded = SimpleNamespace(
        config=SimpleNamespace(to_dict=lambda: config, to_bytes=lambda: json.dumps(config).encode()),
        bundle=SimpleNamespace(to_dict=lambda: bundle, to_bytes=lambda: json.dumps(bundle).encode()),
    )
    plan = {"experiment": {"budget": {"min_disk_bytes": 0, "min_available_memory_bytes": 0}}, "trials": [{"trial_id": "t1"}]}

    async def _fake_finish_trial(*args, **kwargs):
        return args[6], args[7]

    monkeypatch.setattr(trial_runner, "read_trial", lambda path: {"summary": {"ok": True}})
    monkeypatch.setattr("inferyard.runtime.local_host.record_reuse", lambda *a, **kw: None)
    monkeypatch.setattr("inferyard.runtime.local_host.admit", lambda *a, **kw: None)
    monkeypatch.setattr("inferyard.runtime.local_host.safety_policy", lambda p, c: c["safety"])
    monkeypatch.setattr(trial_runner, "finish_trial", _fake_finish_trial)
    monkeypatch.setattr("inferyard.runtime.request_execution.validate_document", lambda *a, **kw: None)

    deps = trial_runner.TrialDependencies(
        preflight=lambda cfg: ({"origin": "http://127.0.0.1:8080", "environment": {"ac_online": True}}, [file_id]),
        adapter=_FakeAdapter,
        lock=_FakeLock,
        sampler=_FakeSampler,
        safety=_make_safety,
        guard=lambda *a, **kw: None,
        scorer=lambda case, ans, pol: {"category": case["category"], "scorer_sha256": "s" * 64, "quality_state": "pass"},
        environment=lambda: {"ac_online": True},
    )

    code, outcome, _ = asyncio.run(
        trial_runner.run_trial(
            plan, "t1", loaded, tmp_path / "out",
            dependencies=deps,
            profile=SingleProfile(
                store=store, kind="run", secret=None, started_at=time.monotonic(),
                allowed_seconds=5.0, review=lambda *_: None,
            ),
        )
    )
    assert periodic_checks >= 1, (code, outcome)
    assert code == 3
    assert outcome["reason"] == "external_cpu_safety_threshold_reached"
    assert any(
        r["trigger"] == "periodic"
        and r["outcome"] == "error"
        and r["error"]["reason"] == "external_cpu_safety_threshold_reached"
        for r in store.safety_rows
    )


"""Unit tests for oMLX engine support and LM Studio removal."""

from __future__ import annotations

import asyncio
import json
from copy import deepcopy
from pathlib import Path
from types import SimpleNamespace

import httpx
import pytest

from inferyard.adapters.local_engines.adapter import LocalEngineAdapter
from inferyard.adapters.local_engines.protocol import (
    VERSION_PATHS,
    queue,
    sanitize_omlx_status,
    service,
)
from inferyard.adapters.native_observation import OpenAIGenerationDecoder
from inferyard.application.memory_decisions import (
    PROTECTED_APPS,
    PROTECTED_BINARIES,
    WINDOWS_PROTECTED_NAMES,
)
from inferyard.catalog import curation, evidence_import, loader
from inferyard.cli.device_output import _ENGINE_NAMES
from inferyard.config import serve_plan
from inferyard.config.local_engines import candidate, launch
from inferyard.contracts.engine_profiles import (
    CROSS_FORMAT_PAIRS,
    DIAGNOSTIC_ENGINES,
    DIRECTORY_FAMILIES,
    LOCAL_FAMILIES,
    SAME_ASSET,
    config_pair_blockers,
)
from inferyard.contracts.engine_timing import OMLX_DEFINITION, capture_timings, engine_rates
from inferyard.errors import PreflightError
from inferyard.platforms.engine_scan_meta import (
    extract_installation_engine_meta,
    has_venv_package,
    read_venv_package_version,
)
from inferyard.platforms.local_engines import detect
from inferyard.platforms.local_engines.startup import validate_arguments
from inferyard.provisioning.managed_engine_receipt import infer_managed_version
from inferyard.provisioning.managed_venv import MANAGED_VENV_FAMILIES, prepare_managed_venv
from inferyard.provisioning.preparation_io import PreparationError
from tests.factories import (
    candidate_request,
    patch_platform,
    venv_python,
    write_dist_metadata,
    write_executable,
    write_installation,
    write_json,
)


def _write_dir_model(
    model_dir: Path,
    config: dict[str, object],
    *,
    weight_file: str = "model.safetensors",
) -> Path:
    model_dir.mkdir(parents=True, exist_ok=True)
    write_json(model_dir / "config.json", config)
    write_json(model_dir / "tokenizer_config.json", {"chat_template": "{{ messages }}"})
    (model_dir / weight_file).write_bytes(b"weights")
    return model_dir


def _make_omlx_venv(venv_dir: Path, *, py_name: str = "python3.12") -> Path:
    (venv_dir / "pyvenv.cfg").parent.mkdir(parents=True, exist_ok=True)
    (venv_dir / "pyvenv.cfg").write_text("home = /usr/bin\nversion = 3.12.0\n", encoding="utf-8")
    py = write_executable(venv_dir / "bin" / py_name, b"#!/bin/sh\nexit 0\n")
    site = venv_dir / "lib" / "python3.12" / "site-packages" / "omlx"
    site.mkdir(parents=True, exist_ok=True)
    (site / "cli.py").write_text("# omlx cli\n", encoding="utf-8")
    return py


def test_contracts_and_protected_names() -> None:
    assert "omlx" in LOCAL_FAMILIES and "omlx" in DIRECTORY_FAMILIES
    assert "omlx" not in DIAGNOSTIC_ENGINES
    assert "lmstudio" not in LOCAL_FAMILIES and "lmstudio" not in DIAGNOSTIC_ENGINES
    assert SAME_ASSET == frozenset(("mlx-lm", "omlx"))
    assert frozenset(("llama-cpp", "omlx")) in CROSS_FORMAT_PAIRS
    assert _ENGINE_NAMES["omlx"] == "oMLX"
    assert "lm studio" in PROTECTED_APPS and "lm studio.exe" in WINDOWS_PROTECTED_NAMES
    assert "omlx" in PROTECTED_APPS and "omlx" in PROTECTED_BINARIES

    left = {
        "definition": "local-engine-config.v1",
        "engine": {"family": "mlx-lm"},
        "model": {"kind": "directory", "local_path": "/models/qwen"},
    }
    right = {
        "definition": "local-engine-config.v1",
        "engine": {"family": "omlx"},
        "model": {"kind": "directory", "local_path": "/models/qwen"},
    }
    assert config_pair_blockers(left, right) == []
    assert "config.model.local_path:different" in config_pair_blockers(
        left, {**right, "model": {"kind": "directory", "local_path": "/models/other"}}
    )


def test_detect_omlx_venv_homebrew_shebang_and_standalone_without_models_root(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    home = tmp_path / "home"
    home.mkdir()
    monkeypatch.setattr(Path, "home", classmethod(lambda cls: home))
    monkeypatch.setattr(Path, "cwd", classmethod(lambda cls: tmp_path / "empty-cwd"))
    (tmp_path / "empty-cwd").mkdir()
    monkeypatch.delenv("VIRTUAL_ENV", raising=False)
    monkeypatch.delenv("CONDA_PREFIX", raising=False)
    monkeypatch.setattr(detect, "_STANDARD_LLAMA_PATHS", ())
    monkeypatch.setattr(detect, "_STANDARD_OMLX_PATHS", ())
    monkeypatch.setattr(detect.shutil, "which", lambda _cmd: None)

    # 1. Homebrew-style script pointing via shebang to libexec venv -> deduplicated into one venv candidate.
    brew_libexec = tmp_path / "brew" / "opt" / "omlx" / "libexec"
    brew_py = _make_omlx_venv(brew_libexec)
    brew_script = write_executable(
        tmp_path / "brew" / "bin" / "omlx",
        f"#!{brew_py}\nfrom omlx.cli import main\nmain()\n",
    )

    # 2. Standalone ~/.omlx/bin/omlx shim (non-venv shell script).
    home_shim = write_executable(home / ".omlx" / "bin" / "omlx", "#!/bin/sh\nexec omlx-cli \"$@\"\n")

    # 3. oMLX.app bundle passed via extra_paths.
    app_cli = write_executable(
        tmp_path / "Applications" / "oMLX.app" / "Contents" / "MacOS" / "omlx-cli",
        b"\xcf\xfa\xed\xfe-macho",
    )

    result = detect.detect_local_engines(
        extra_paths=[brew_script, tmp_path / "Applications" / "oMLX.app"]
    )
    assert result["definition"] == "local-engine-detect.v1"
    omlx_cands = [c for c in result["candidates"] if c["family"] == "omlx"]
    exes = {c["executable"] for c in omlx_cands}
    assert str(brew_py.resolve()) in exes or str(brew_py) in exes
    assert str(brew_script.resolve()) not in exes
    assert str(home_shim.resolve()) in exes
    assert str(app_cli.resolve()) in exes
    assert len(omlx_cands) == 3
    for cand in result["candidates"]:
        assert "models_root" not in cand


def test_build_installation_omlx_venv_and_standalone_and_rejects_lmstudio(tmp_path: Path) -> None:
    venv_dir = tmp_path / "omlx-venv"
    py = _make_omlx_venv(venv_dir)
    venv_inst = detect.build_installation("omlx", py)
    assert venv_inst["family"] == "omlx"
    assert venv_inst["runtime_roots"] == [str(venv_dir.resolve())]
    assert "models_root" not in venv_inst

    cellar_bin = write_executable(tmp_path / "cellar" / "bin" / "omlx", b"binary")
    (tmp_path / "cellar" / "lib").mkdir()
    link = tmp_path / "bin" / "omlx"
    link.parent.mkdir()
    link.symlink_to(cellar_bin)
    bin_inst = detect.build_installation("omlx", link)
    assert bin_inst["family"] == "omlx"
    assert set(bin_inst["runtime_roots"]) == {
        str((tmp_path / "cellar" / "bin").resolve()),
        str((tmp_path / "cellar" / "lib").resolve()),
    }

    with pytest.raises(PreflightError, match="local_engine_direct_family_invalid"):
        detect.build_installation("lmstudio", cellar_bin)


def test_managed_venv_receipt_and_scan_meta_for_omlx(tmp_path: Path) -> None:
    assert "omlx" in MANAGED_VENV_FAMILIES
    assert infer_managed_version(family="omlx", packages=["omlx==0.2.15"]) == "0.2.15"

    dest = tmp_path / "engines" / "omlx-managed"

    def fake_run(cmd: list[str], **_kwargs: object) -> None:
        if cmd[1] == "venv":
            vdir = Path(cmd[-1])
            (vdir / "pyvenv.cfg").parent.mkdir(parents=True, exist_ok=True)
            (vdir / "pyvenv.cfg").write_text("home = /usr/bin\nversion = 3.12.0\n", encoding="utf-8")
            write_executable(venv_python(dest), b"#!/bin/sh\nexit 0\n")
        elif cmd[1] == "pip":
            write_dist_metadata(dest / "venv", "omlx", "omlx", version="0.2.15")

    res = prepare_managed_venv(
        dest,
        family="omlx",
        packages=["omlx==0.2.15"],
        uv_finder=lambda: "/usr/bin/uv",
        runner=fake_run,
    )
    assert res["family"] == "omlx" and res["version"] == "0.2.15"
    assert has_venv_package(dest / "venv", "omlx") is True
    assert read_venv_package_version(dest / "venv", "omlx") == "0.2.15"

    inst_path = Path(res["installation_path"])
    inst_doc = json.loads(inst_path.read_text(encoding="utf-8"))
    meta = extract_installation_engine_meta(inst_path, inst_doc, deletable_roots=[tmp_path / "engines"])
    assert meta["family"] == "omlx" and meta["version"] == "0.2.15" and meta["managed"] is True


def test_launch_startup_serve_plan_candidate_adopt_and_service_args(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    patch_platform(monkeypatch, "Darwin")
    mlx_dir = _write_dir_model(
        tmp_path / "models" / "Qwen3-4B-MLX-4bit",
        {"model_type": "qwen3", "max_position_embeddings": 32768, "quantization": {"bits": 4}},
    )
    awq_dir = _write_dir_model(
        tmp_path / "models" / "Qwen3-AWQ",
        {"model_type": "qwen3", "max_position_embeddings": 32768, "quantization_config": {"quant_method": "awq"}},
    )
    py_exe = _make_omlx_venv(tmp_path / "engines" / "omlx-venv" / "venv")
    bin_exe = write_executable(tmp_path / "engines" / "omlx-bin" / "omlx-cli", b"bin")

    # Launch formal vs standalone for venv python & standalone binary.
    omlx_base = tmp_path / "base"
    formal_py, _ = launch.startup(
        {"family": "omlx", "executable": str(py_exe), "working_directory": str(tmp_path)},
        mlx_dir, mlx_dir.name, 8192, 48857,
        options=launch.StartupOptions(omlx_base_path=omlx_base, standalone=False),
    )
    assert formal_py[:3] == ["-m", "omlx.cli", "serve"]
    assert "--headless" in formal_py and "--no-cache" in formal_py
    assert formal_py[formal_py.index("--max-concurrent-requests") + 1] == "1"
    assert formal_py[formal_py.index("--base-path") + 1] == str(omlx_base)

    standalone_bin, _ = launch.startup(
        {"family": "omlx", "executable": str(bin_exe), "working_directory": str(tmp_path)},
        mlx_dir, mlx_dir.name, 8192, 48857,
        options=launch.StartupOptions(omlx_base_path=omlx_base, standalone=True),
    )
    assert standalone_bin[0] == "serve"
    assert "--headless" not in standalone_bin and "--no-cache" not in standalone_bin
    assert standalone_bin[standalone_bin.index("--base-path") + 1] == str(omlx_base)

    # Serve plan: creates omlx-base, ensures HF cache, rejects incompatible quant.
    monkeypatch.delenv("HF_HUB_CACHE", raising=False)
    monkeypatch.delenv("HF_HOME", raising=False)
    monkeypatch.setattr(Path, "home", classmethod(lambda cls: tmp_path / "empty-home"))
    inst_py = write_installation(tmp_path / "engines" / "omlx-venv", "omlx", py_exe)
    plan = serve_plan.prepare(
        SimpleNamespace(
            model_path=mlx_dir, context_size=8192, port=48857,
            out=tmp_path / "serve-out", installation=inst_py,
            engine_path=None, runtime_receipt=None,
        )
    )
    assert plan["family"] == "omlx" and plan["model_kind"] == "directory"
    assert (tmp_path / "serve-out" / "omlx-base").is_dir()
    assert "--base-path" in plan["argv"] and "--no-cache" not in plan["argv"]
    assert Path(plan["environment"]["HF_HUB_CACHE"]).is_dir()

    with pytest.raises(PreparationError, match="directory_quant_incompatible"):
        serve_plan.prepare(
            SimpleNamespace(
                model_path=awq_dir, context_size=8192, port=48857,
                out=tmp_path / "serve-bad", installation=inst_py,
                engine_path=None, runtime_receipt=None,
            )
        )

    # Candidate create (fresh + adopt running managed service).
    cand_out = tmp_path / "cand-fresh"
    created = candidate.create(
        candidate_request(
            installation=inst_py, model_path=mlx_dir, out=cand_out,
            output_root=tmp_path / "results", bundle_path=Path("zh-smoke"),
        )
    )
    assert created["family"] == "omlx"
    assert (cand_out / "omlx-base").is_dir()
    desc = created["candidates"][0]["description"]
    assert desc["launch"]["kind"] == "direct_process"
    assert "--no-cache" in desc["launch"]["argv"]
    assert (cand_out / "candidate.toml").read_text(encoding="utf-8").find(mlx_dir.name) != -1

    # Adopt running managed oMLX service.
    running_argv = [
        str(py_exe), "-m", "omlx.cli", "serve", "--model-dir", str(mlx_dir.resolve()),
        "--host", "127.0.0.1", "--port", "48857", "--base-path", str(tmp_path / "svc-base"),
    ]
    monkeypatch.setattr(
        candidate,
        "_observe_managed_process",
        lambda _pid, _sys: (running_argv, py_exe.resolve(), tmp_path.resolve()),
    )
    adopted = candidate.create(
        candidate_request(
            installation=inst_py, model_path=mlx_dir, out=tmp_path / "cand-adopt",
            output_root=tmp_path / "results", bundle_path=Path("zh-smoke"), server_pid=4242,
        )
    )
    assert adopted["family"] == "omlx"
    assert f'served_model = "{mlx_dir.name}"' in (tmp_path / "cand-adopt" / "candidate.toml").read_text(encoding="utf-8")

    # Startup validation: all entrypoint forms + credential rejection.
    resolved_model = str(mlx_dir.resolve())
    for valid_args in (
        ["-m", "omlx.cli", "serve", "--model-dir", resolved_model, "--headless"],
        ["-m", "omlx", "serve", "--model-dir", resolved_model],
        ["serve", "--model-dir", resolved_model],
        ["/opt/homebrew/bin/omlx", "serve", "--model-dir", resolved_model],
        ["/Applications/oMLX.app/Contents/MacOS/omlx-cli", "serve", "--model-dir", resolved_model],
    ):
        validate_arguments({
            "engine": {"family": "omlx", "startup_args": valid_args},
            "model": {"local_path": resolved_model},
            "conditions": {"context_size": 8192},
        })
    with pytest.raises(PreflightError, match="engine_credentials_forbidden"):
        validate_arguments({
            "engine": {"family": "omlx", "startup_args": ["serve", "--model-dir", resolved_model, "--api-key", "secret"]},
            "model": {"local_path": resolved_model},
            "conditions": {"context_size": 8192},
        })


def test_omlx_protocol_adapter_discovery_idle_and_timings() -> None:
    assert VERSION_PATHS["omlx"] == "/api/status"
    sanitized = sanitize_omlx_status(
        json.dumps({
            "status": "ok", "version": "0.2.15",
            "active_requests": 0, "waiting_requests": 0, "models_loading": 0,
            "private_path": "/Users/secret",
        })
    )
    assert "private_path" not in sanitized
    assert queue("omlx", "qwen", None, sanitized)["idle"] is True
    assert queue("omlx", "qwen", None, {**sanitized, "active_requests": 1})["idle"] is False
    assert queue("omlx", "qwen", None, {**sanitized, "waiting_requests": 2})["idle"] is False
    assert queue("omlx", "qwen", None, {**sanitized, "models_loading": 1})["idle"] is False

    cfg = {
        "engine": {"adapter": "local_openai_v1", "family": "omlx", "served_model": "qwen-4bit"},
        "model": {"local_path": "/models/qwen-4bit"},
        "generation": {"temperature": 0, "max_tokens": 32},
        "conditions": {"context_size": 8192},
        "execution": {"idle_wait_seconds": 0.1},
    }
    svc = service("omlx", sanitized, cfg, health={"status": "healthy", "pid": 123}, expected_pid=123)
    assert svc == {"engine": "omlx", "version": "0.2.15", "served_model": "qwen-4bit", "version_source": "/api/status"}

    status_payload = {
        "status": "ok", "version": "0.2.15",
        "active_requests": 1, "waiting_requests": 0, "models_loading": 0,
        "extra_ignored": "drop-me",
    }
    binding = {"pid": 123, "start_ticks": 456, "workers": []}

    def handler(request: httpx.Request) -> httpx.Response:
        if request.method == "POST":
            chunks = [
                {"choices": [{"index": 0, "delta": {"content": "hello"}, "finish_reason": None}]},
                {"choices": [{"index": 0, "delta": {}, "finish_reason": "stop"}]},
                {
                    "choices": [],
                    "usage": {
                        "prompt_tokens": 120,
                        "completion_tokens": 20,
                        "total_tokens": 140,
                        "prompt_tokens_details": {"cached_tokens": 20},
                        "prompt_eval_duration": 0.25,
                        "prompt_tokens_per_second": 412.5,
                        "generation_duration": 0.4,
                        "generation_tokens_per_second": 52.5,
                    },
                },
            ]
            body = "".join(f"data: {json.dumps(c)}\n\n" for c in chunks) + "data: [DONE]\n\n"
            return httpx.Response(200, content=body.encode())
        if request.url.path == "/v1/models":
            return httpx.Response(200, json={"data": [{"id": "qwen-4bit"}]})
        if request.url.path == "/v1/models/status":
            return httpx.Response(
                200, json={"models": [{"id": "qwen-4bit", "model_path": "/models/qwen-4bit"}]}
            )
        if request.url.path == "/health":
            return httpx.Response(200, json={"status": "healthy", "pid": 123})
        if request.url.path == "/api/status":
            return httpx.Response(200, json=status_payload)
        return httpx.Response(404)

    adapter = LocalEngineAdapter(
        "http://127.0.0.1:8765",
        transport=httpx.MockTransport(handler),
        binding_verifier=lambda _c: deepcopy(binding),
        start_ticks=lambda _p: 456,
    )
    adapter.capture_arrivals = True

    async def exercise() -> tuple[dict, bool, bool, list[dict]]:
        try:
            obs = await adapter.discover(cfg)
            busy_ready = await adapter.wait_ready(seconds=0.03)
            status_payload["active_requests"] = 0
            idle_ready = await adapter.wait_ready(seconds=0.1)
            events: list[tuple[str, dict]] = []
            await adapter.generate(
                {"model": "qwen-4bit", "messages": [{"role": "user", "content": "hi"}], "stream": True},
                5.0,
                lambda kind, data, _ts: events.append((kind, data)),
            )
            return obs, busy_ready, idle_ready, [d for k, d in events if k == "engine_timings"]
        finally:
            await adapter.close()

    obs, busy_ready, idle_ready, timing_events = asyncio.run(exercise())
    assert obs["family"] == "omlx"
    assert "/v1/models/status" in obs["endpoints"]
    assert "extra_ignored" not in obs["endpoints"]["/api/status"]["body"]
    assert busy_ready is False and idle_ready is True
    assert adapter.timing_definition == OMLX_DEFINITION
    assert len(timing_events) == 1
    rec = timing_events[0]
    assert rec["definition"] == OMLX_DEFINITION and rec["final"] is True
    assert rec["cache_n"] == 20 and rec["prompt_n"] == 100 and rec["predicted_n"] == 20
    assert rec["prompt_ms"] == 250.0 and rec["predicted_ms"] == 400.0
    assert rec["prompt_per_second"] == 412.5 and rec["predicted_per_second"] == 52.5

    rates = engine_rates({"execution_state": "completed", "engine_build_verified": False, "engine_timings": [rec]})
    assert rates["L06"]["value"] == 412.5 and rates["L06"]["source"] == OMLX_DEFINITION
    assert rates["L07"]["value"] == 52.5 and rates["L07"]["source"] == OMLX_DEFINITION

    # Fallback when predicted_per_second is absent uses predicted_n / predicted_ms (no -1 shift).
    fallback_rec = capture_timings(
        {"cache_n": 0, "prompt_n": 50, "prompt_ms": 100.0, "predicted_n": 20, "predicted_ms": 500.0},
        final=True,
        definition=OMLX_DEFINITION,
    )
    fallback_rates = engine_rates(
        {"execution_state": "completed", "engine_build_verified": False, "engine_timings": [fallback_rec]}
    )
    assert fallback_rates["L07"]["value"] == 40.0

    # Decoder ignores malformed negative or boolean oMLX usage timing fields.
    dec = OpenAIGenerationDecoder("0" * 32, "0" * 32, streaming=False, t_send_ns=1)
    dec._check_ids({"usage": {"prompt_tokens": 10, "completion_tokens": 5, "generation_duration": -1.0}})
    assert dec.timings is None


def test_catalog_helpers_support_omlx() -> None:
    assert curation._normalize_catalog_engine("omlx") == ("omlx", True)
    assert evidence_import._normalize_engine("omlx") == "omlx"
    assert evidence_import._resolve_backend(None, "omlx") == "metal"
    assert loader._resolve_legacy_pool({}, "omlx", {"polystrata_models", "mlx_models", "ninfer_models", "fallback_models"}) == "mlx_models"

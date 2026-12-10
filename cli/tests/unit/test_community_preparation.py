"""Installed preparation preserves authoritative packaged bundles without overwriting."""

import json
import platform
import tomllib
from pathlib import Path

import pytest

import inferyard.config.community_workspace as workspace_mod
import inferyard.platforms.engine_fit as fit_mod
import inferyard.platforms.identity as identity_mod
from inferyard.cli import main
from inferyard.config.community_workspace import sync_workspace_bundles
from inferyard.node.report_export import iter_job_run_dirs
from inferyard.platforms.device_preflight import discover_models
from tests.factories import sha256_hex, write_executable, write_gguf, write_json
from tests.helpers import symlink_or_skip

ROOT = Path(__file__).parents[2]


def invoke(capsys, args):
    code = main(args)
    return code, json.loads(capsys.readouterr().out)


@pytest.mark.parametrize("name", ["zh-smoke", "zh-core", "zh-svg-pelican", "zh-context-speed"])
def test_init_preserves_authoritative_bytes_and_review(tmp_path, capsys, name):
    out = tmp_path / "中文 workspace"
    code, result = invoke(capsys, ["init", "--out", str(out), "--bundle", name])
    assert code == 0 and result["status"] == "prepared"
    assert result["evidence_dir"] is None and result["run_id"] is None
    source = (ROOT.parent / f"benchmarks/bundles/{name}.json").read_bytes()
    assert (out / f"bundles/{name}.json").read_bytes() == source
    assert result["details"]["bundle_sha256"] == sha256_hex(source)
    assert result["details"]["bundles"] == [
        {
            "bundle": name,
            "bundle_path": result["details"]["bundle_path"],
            "bundle_sha256": result["details"]["bundle_sha256"],
            "bundle_source": "builtin",
        }
    ]
    assert result["details"]["ready_to_run"] is False
    assert set(result["details"]["configs"]) == {"linux", "macos", "windows"}
    assert not list((out / "results").iterdir())
    code, again = invoke(capsys, ["init", "--out", str(out)])
    assert code == 2 and again["limitations"] == ["output_exists"]
    assert (out / f"bundles/{name}.json").read_bytes() == source


def test_config_create_batches_multiple_bundles_without_model_sha256(tmp_path, capsys, monkeypatch):
    ws = tmp_path / "ws"
    assert invoke(capsys, ["init", "--out", str(ws)])[0] == 0
    model = write_gguf(tmp_path / "models" / "Qwen3-Test.gguf", arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 4096)
    engine = write_executable(tmp_path / "engines" / "llama-server")

    hashed_paths: list[Path] = []
    real_hash = identity_mod.hash_file
    monkeypatch.setattr(identity_mod, "hash_file", lambda p, expected=None: (hashed_paths.append(Path(p).resolve()) or real_hash(p, expected)))

    bundle_names = ["zh-core", "zh-svg-pelican", "zh-smoke"]
    (ws / "bundles" / "zh-smoke.json").write_bytes((ROOT.parent / "benchmarks/bundles/zh-smoke.json").read_bytes())
    args = ["config", "create", "--engine", str(engine), "--model", str(model), "--results", str(ws / "results"), "--port", "48899"]
    for b in bundle_names:
        args.extend(["--bundle", b if b != "zh-smoke" else str(ws / "bundles" / f"{b}.json"), "--out", str(ws / "candidates" / b)])

    code, res = invoke(capsys, args)
    assert code == 0, res
    assert model.resolve() not in hashed_paths
    cands = res["details"]["candidates"]
    assert len(cands) == 3
    for idx, b in enumerate(bundle_names):
        expected_id = json.loads((ws / "bundles" / f"{b}.json").read_text(encoding="utf-8"))["bundle_id"]
        assert cands[idx]["bundle_id"] == expected_id
        assert cands[idx]["description"]["definition"] == "local-engine-description.v2"
        assert cands[idx]["description"]["family"] == "llama-cpp"
        assert "content_sha256" not in cands[idx]["description"]["assets"]["model"]
        assert Path(cands[idx]["candidate"]).is_file()


def test_bounded_model_discovery_and_engine_fit_skip_weight_hashing(tmp_path, capsys, monkeypatch):
    root = tmp_path / "models"
    valid_gguf = write_gguf(root / "sub" / "valid.gguf", arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 1024)
    for ignored in (root / "venv" / "ignored.gguf", root / ".hidden" / "ignored.gguf", root / "a/b/c/d/e/too_deep.gguf"):
        write_gguf(ignored, arch="qwen3", chat_template="{{ messages }}", payload=b"0" * 1024)
    assert [Path(m["path"]).resolve() for m in discover_models([root])] == [valid_gguf.resolve()]

    monkeypatch.setattr(fit_mod, "stable_file_digest", lambda *_a, **_kw: (_ for _ in ()).throw(AssertionError("unexpected weight hash")))
    monkeypatch.setattr(fit_mod, "host_identity", lambda: {"sha256": "a" * 64})
    plan_gguf = tmp_path / "plan-gguf"
    assert invoke(capsys, ["engine-fit", "plan", "--model", str(valid_gguf), "--out", str(plan_gguf)])[0] == 0
    saved_gguf = json.loads((plan_gguf / "plan.json").read_text(encoding="utf-8"))
    assert "sha256" not in saved_gguf["model"] and "sha256" not in saved_gguf["model"]["files"][0]
    assert isinstance(saved_gguf["model"]["files"][0]["mtime_ns"], int)

    dir_model = tmp_path / "dir-model"
    write_json(dir_model / "config.json", {"model_type": "qwen3"})
    (dir_model / "model.safetensors").write_bytes(b"0" * 2048)
    plan_dir = tmp_path / "plan-dir"
    assert invoke(capsys, ["engine-fit", "plan", "--model", str(dir_model), "--engines", "mlx-lm", "--out", str(plan_dir)])[0] == 0
    assert "sha256" not in json.loads((plan_dir / "plan.json").read_text(encoding="utf-8"))["model"]

    res_root = tmp_path / "results"
    for rel in ("run-1", "batch-1/runs/run-2", "deep/x/y/z"):
        write_json(res_root / rel / "inputs.json", {})
    assert iter_job_run_dirs(res_root) == [res_root / "batch-1" / "runs" / "run-2", res_root / "run-1"]


def test_config_create_with_explicit_preflight_resolves_registered_bundle_name(tmp_path, capsys, monkeypatch):
    if platform.system() != "Darwin" or platform.machine().lower() != "arm64":
        pytest.skip("Darwin arm64 preflight candidate path")

    monkeypatch.chdir(tmp_path)
    model = write_gguf(tmp_path / "models" / "Llama-Test.gguf", arch="llama", context_length=32768, chat_template="{{ messages }}", payload=b"0" * 1024)
    eng_dir = tmp_path / "engines"
    engine = write_executable(eng_dir / "llama-server", "#!/bin/sh\necho 'version: 10743 (adfffbe41)'\n")
    (eng_dir / "libggml-metal.dylib").write_bytes(b"metal")

    preflight_dir = tmp_path / "preflight" / "dev-1"
    code, _ = invoke(capsys, ["device-check", "--model", str(model), "--out", str(preflight_dir), "--json"])
    assert code in (0, 2)
    pf_path = preflight_dir / "device-preflight.json"
    if json.loads(pf_path.read_text(encoding="utf-8")).get("recommendation", {}).get("status") != "recommended":
        pytest.skip("host hardware blocked recommendation in device-check")

    cand_out = tmp_path / "cand-preflight"
    code, res = invoke(
        capsys,
        ["config", "create", "--preflight", str(pf_path), "--engine", str(engine), "--bundle", "zh-core", "--results", str(tmp_path / "results"), "--out", str(cand_out)],
    )
    assert code == 0, res
    assert (cand_out / "zh-core-v3.json").is_file() and (cand_out / "candidate.toml").is_file()


def _downgrade_managed_bundle(ws: Path, name: str, mutate, *, drop_source: bool = False) -> bytes:
    bundle_path = ws / "bundles" / f"{name}.json"
    doc = json.loads(bundle_path.read_text(encoding="utf-8"))
    mutate(doc)
    stale_raw = (json.dumps(doc, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    bundle_path.write_bytes(stale_raw)
    stale_sha = sha256_hex(stale_raw)
    prep_path = ws / "preparation.json"
    prep = json.loads(prep_path.read_text(encoding="utf-8"))
    for item in prep["bundles"]:
        if item["bundle"] == name:
            item["bundle_sha256"] = stale_sha
            if drop_source:
                item.pop("bundle_source", None)
    if prep.get("bundle") == name:
        prep["bundle_sha256"] = stale_sha
    prep_path.write_text(json.dumps(prep, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    return stale_raw


def test_config_create_refreshes_stale_managed_workspace_bundle_with_legacy_fields(
    tmp_path, capsys, monkeypatch
):
    ws = tmp_path / "ws"
    assert invoke(capsys, ["init", "--out", str(ws)])[0] == 0
    stale_raw = _downgrade_managed_bundle(
        ws,
        "zh-core",
        lambda doc: doc.update(
            version="2.0.0-draft.1",
            review_provenance=[
                {"source_json": "{}", "source_sha256": "a" * 64, "source_content_sha256": "b" * 64}
            ],
        ),
        drop_source=True,
    )
    known_legacy = workspace_mod._LEGACY_BUILTIN_BUNDLE_SHA256["zh-core"]
    assert "5296dd8c59613e1142a0e9ec887509ab8d7266f49f88a614d343188640fc15c6" in known_legacy
    monkeypatch.setitem(
        workspace_mod._LEGACY_BUILTIN_BUNDLE_SHA256,
        "zh-core",
        known_legacy | {sha256_hex(stale_raw)},
    )
    model = write_gguf(
        tmp_path / "models" / "SmolLM2.gguf",
        arch="llama",
        chat_template="{{ messages }}",
        payload=b"0" * 4096,
    )
    engine = write_executable(tmp_path / "engines" / "llama-server")
    out_dir = ws / "candidates" / "zh-core-1"
    code, res = invoke(
        capsys,
        [
            "config", "create", "--engine", str(engine), "--model", str(model),
            "--results", str(ws / "results"), "--port", "48899",
            "--bundle", str(ws / "bundles" / "zh-core.json"), "--out", str(out_dir),
        ],
    )
    assert code == 0, res
    expected_raw = (ROOT.parent / "benchmarks/bundles/zh-core.json").read_bytes()
    expected_sha = sha256_hex(expected_raw)
    assert (ws / "bundles" / "zh-core.json").read_bytes() == expected_raw
    prep = json.loads((ws / "preparation.json").read_text(encoding="utf-8"))
    assert prep["bundle_sha256"] == expected_sha
    zh_core_entry = next(b for b in prep["bundles"] if b["bundle"] == "zh-core")
    assert zh_core_entry["bundle_sha256"] == expected_sha
    assert zh_core_entry["bundle_source"] == "builtin"
    candidate_cfg = tomllib.loads((out_dir / "candidate.toml").read_text(encoding="utf-8"))
    assert candidate_cfg["bundle"]["version"] == json.loads(expected_raw)["version"]


def test_progress_stays_read_only_and_invalidates_stale_candidate_before_sync(tmp_path, capsys):
    ws = tmp_path / "ws"
    assert invoke(capsys, ["init", "--out", str(ws)])[0] == 0
    _downgrade_managed_bundle(
        ws,
        "zh-core",
        lambda doc: doc.update(
            version="2.0.0-draft.1",
            review_provenance=[
                {"source_json": "{}", "source_sha256": "a" * 64, "source_content_sha256": "b" * 64}
            ],
        ),
    )
    write_json(
        ws / "preflight" / "device-1" / "device-preflight.json",
        {
            "kind": "device_preflight.v1",
            "hardware": {"platform": "Darwin"},
            "recommendation": {"status": "recommended"},
        },
    )
    stale_cand_dir = ws / "candidates" / "zh-core-1"
    stale_cand_dir.mkdir(parents=True)
    stale_toml = stale_cand_dir / "candidate.toml"
    stale_toml.write_text(
        f'[bundle]\npath = "{(ws / "bundles" / "zh-core.json").as_posix()}"\n'
        'version = "2.0.0-draft.1"\n',
        encoding="utf-8",
    )
    write_json(
        stale_cand_dir / "preparation.json",
        {
            "kind": "local-engine-candidate.v1",
            "schema_version": 3,
            "bundle": str(ws / "bundles" / "zh-core.json"),
            "candidate": str(stale_toml),
        },
    )

    bundle_before = sha256_hex((ws / "bundles" / "zh-core.json").read_bytes())
    prep_before = sha256_hex((ws / "preparation.json").read_bytes())

    code, progress = invoke(capsys, ["progress", "--workspace", str(ws)])
    assert code == 0, progress
    assert sha256_hex((ws / "bundles" / "zh-core.json").read_bytes()) == bundle_before
    assert sha256_hex((ws / "preparation.json").read_bytes()) == prep_before
    zh_core = next(b for b in progress["bundles"] if b["bundle"] == "zh-core")
    assert zh_core["phase"] == "candidate_missing"
    assert zh_core["candidate_path"] is None
    assert zh_core["next_action"] == "prepare_candidate"

    speed_ws = tmp_path / "speed-ws"
    assert invoke(capsys, ["init", "--out", str(speed_ws), "--bundle", "zh-context-speed"])[0] == 0
    speed_version = json.loads(
        (speed_ws / "bundles" / "zh-context-speed.json").read_text(encoding="utf-8")
    )["version"]
    _downgrade_managed_bundle(
        speed_ws,
        "zh-context-speed",
        lambda doc: doc.update(case_review_records=[]),
    )
    write_json(
        speed_ws / "preflight" / "device-1" / "device-preflight.json",
        {
            "kind": "device_preflight.v1",
            "hardware": {"platform": "Darwin"},
            "recommendation": {"status": "recommended"},
        },
    )
    speed_cand_dir = speed_ws / "candidates" / "zh-context-speed-1"
    speed_cand_dir.mkdir(parents=True)
    speed_toml = speed_cand_dir / "candidate.toml"
    speed_toml.write_text(
        f'[bundle]\npath = "{(speed_ws / "bundles" / "zh-context-speed.json").as_posix()}"\n'
        f'version = "{speed_version}"\n',
        encoding="utf-8",
    )
    write_json(
        speed_cand_dir / "preparation.json",
        {
            "kind": "config_candidate.v1",
            "schema_version": 3,
            "bundle": str(speed_ws / "bundles" / "zh-context-speed.json"),
            "candidate": str(speed_toml),
        },
    )
    speed_before = sha256_hex((speed_ws / "bundles" / "zh-context-speed.json").read_bytes())
    speed_code, speed_progress = invoke(capsys, ["progress", "--workspace", str(speed_ws)])
    assert speed_code == 0, speed_progress
    assert sha256_hex((speed_ws / "bundles" / "zh-context-speed.json").read_bytes()) == speed_before
    speed_bundle = speed_progress["bundles"][0]
    assert speed_bundle["phase"] == "candidate_missing"
    assert speed_bundle["candidate_path"] is None
    assert speed_bundle["next_action"] == "prepare_candidate"


def test_workspace_bundle_sync_preserves_same_name_local_manual_edits_and_symlinks(
    tmp_path, capsys
):
    local_src = tmp_path / "zh-core.json"
    local_doc = json.loads((ROOT.parent / "benchmarks/bundles/zh-core.json").read_text(encoding="utf-8"))
    local_doc["license_note"] = "Local corpus attribution"
    local_raw = (json.dumps(local_doc, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    local_src.write_bytes(local_raw)

    local_ws = tmp_path / "same-name-local-ws"
    assert invoke(capsys, ["init", "--out", str(local_ws), "--bundle", str(local_src)])[0] == 0
    local_prep = json.loads((local_ws / "preparation.json").read_text(encoding="utf-8"))
    assert local_prep["bundles"][0]["bundle_source"] == "local"
    assert invoke(capsys, ["progress", "--workspace", str(local_ws)])[0] == 0
    assert (local_ws / "bundles" / "zh-core.json").read_bytes() == local_raw

    model = write_gguf(
        tmp_path / "models" / "LocalCheck.gguf",
        arch="llama",
        chat_template="{{ messages }}",
        payload=b"0" * 4096,
    )
    engine = write_executable(tmp_path / "engines" / "llama-server")
    code, res = invoke(
        capsys,
        [
            "config", "create", "--engine", str(engine), "--model", str(model),
            "--results", str(local_ws / "results"), "--port", "48899",
            "--bundle", str(local_ws / "bundles" / "zh-core.json"),
            "--out", str(local_ws / "candidates" / "zh-core-1"),
        ],
    )
    assert code == 0, res
    assert (local_ws / "bundles" / "zh-core.json").read_bytes() == local_raw

    # Legacy workspace without bundle_source must also never overwrite a same-name local copy.
    local_prep["bundles"][0].pop("bundle_source", None)
    (local_ws / "preparation.json").write_text(
        json.dumps(local_prep, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )
    assert sync_workspace_bundles(local_ws) is False
    assert (local_ws / "bundles" / "zh-core.json").read_bytes() == local_raw

    ws = tmp_path / "ws"
    assert invoke(capsys, ["init", "--out", str(ws)])[0] == 0

    manual_path = ws / "bundles" / "zh-core.json"
    manual_doc = json.loads(manual_path.read_text(encoding="utf-8"))
    manual_doc["license_note"] = "user manual edit"
    manual_raw = (json.dumps(manual_doc, ensure_ascii=False, indent=2) + "\n").encode("utf-8")
    manual_path.write_bytes(manual_raw)

    pelican_path = ws / "bundles" / "zh-svg-pelican.json"
    outside = tmp_path / "outside.json"
    outside_raw = b'{"bundle_id":"outside","version":"0.0.1"}\n'
    outside.write_bytes(outside_raw)
    prep_path = ws / "preparation.json"
    prep = json.loads(prep_path.read_text(encoding="utf-8"))
    for item in prep["bundles"]:
        if item["bundle"] == "zh-svg-pelican":
            item["bundle_sha256"] = sha256_hex(outside_raw)
    prep_path.write_text(json.dumps(prep, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    pelican_path.unlink()
    symlink_or_skip(pelican_path, outside)

    assert sync_workspace_bundles(ws) is False
    assert manual_path.read_bytes() == manual_raw
    assert pelican_path.is_symlink() and outside.read_bytes() == outside_raw


def test_packaged_example_configs_have_context_budget_headroom():
    configs_dir = ROOT / "src" / "inferyard" / "data" / "community" / "configs"
    for name in ("linux.example.toml", "macos.example.toml", "windows.example.toml"):
        doc = tomllib.loads((configs_dir / name).read_text(encoding="utf-8"))
        assert doc["conditions"]["context_size"] > doc["generation"]["max_tokens"], name
    macos = tomllib.loads((configs_dir / "macos.example.toml").read_text(encoding="utf-8"))
    assert macos["conditions"]["context_size"] == 8192

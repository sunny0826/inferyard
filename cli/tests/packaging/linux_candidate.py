"""Linux candidate preparation helpers for ci_model_e2e.py."""

from __future__ import annotations

import json
import tomllib
from pathlib import Path


def fill_linux_template(template, out_dir, *, bundle, assets, results):
    details = json.loads((assets / "assets.json").read_text(encoding="utf-8"))
    startup_args = [
        "-m",
        str(details["model"]["path"]),
        "-ngl",
        "0",
        "-t",
        "4",
        "-tb",
        "4",
        "-c",
        "4096",
        "-np",
        "1",
        "--host",
        "127.0.0.1",
        "--port",
        "48857",
        "--no-webui",
        "--reasoning",
        "off",
        "--jinja",
        "--chat-template-kwargs",
        '{"enable_thinking":false}',
        "--no-cache-prompt",
        "--no-cache-idle-slots",
        "--cache-ram",
        "0",
        "--slots",
    ]
    from inferyard.platforms.identity import environment_snapshot

    observed = environment_snapshot()
    required = {
        "profile": observed.get("profile"),
        "governor": observed.get("governor"),
        "ac_online": observed.get("ac_online"),
    }
    unavailable = sorted(key for key, value in required.items() if value is None)
    if unavailable:
        raise SystemExit(
            f"linux environment fields unavailable: {unavailable}; "
            "this machine does not satisfy the strict Linux environment admission"
        )
    epp = observed.get("epp")
    replacements = {
        "REPLACE_DEVICE_ID": "ci-linux-x64",
        "REPLACE_MODEL_NAME": "SmolLM2 135M Instruct",
        "REPLACE_MODEL_REVISION": "local",
        "REPLACE_MODEL_PATH": str(details["model"]["path"]),
        "REPLACE_ASSET_DIR": assets.name,
        "REPLACE_TEMPLATE_SHA256": details["template"]["sha256"],
        "REPLACE_ENGINE_PATH": str(details["engine"]["path"]),
        "REPLACE_ENGINE_SHA256": details["engine"]["sha256"],
        '"REPLACE_EXACT_STARTUP_ARGUMENTS"': ", ".join(json.dumps(item) for item in startup_args),
        "REPLACE_SELECTED_BUNDLE": bundle,
        "REPLACE_BUNDLE_VERSION": json.loads(
            (out_dir / "bundles" / f"{bundle}.json").read_text(encoding="utf-8")
        )["version"],
        "REPLACE_ACTUAL_BACKGROUND_LOAD": "ci disposable runner",
        "\nthreads = 1": "\nthreads = 4",
        "\nthreads_batch = 1": "\nthreads_batch = 4",
        '"../results"': json.dumps(str(results)),
        '"REPLACE_MEMORY_BUDGET_BYTES"': "1073741824",
        '"REPLACE_DISK_BUDGET_BYTES"': "5368709120",
        'profile = "unknown"': f'profile = "{required["profile"]}"',
        'governor = "unknown"': f'governor = "{required["governor"]}"',
        'epp = "unknown"': (
            f'epp = "{epp}"' if epp is not None else 'epp = "unknown"\nrequire_epp_match = false'
        ),
        "\nac_online = true": f"\nac_online = {str(required['ac_online']).lower()}",
        "\nseed = 42": "\nseed = 1",
        'seed_support = "unknown"': 'seed_support = "supported"',
    }
    text = template.read_text(encoding="utf-8")
    for old, new in replacements.items():
        if old not in text:
            raise SystemExit(f"linux template lost placeholder {old}")
        text = text.replace(old, new)
    candidate_dir = out_dir / "candidate"
    candidate_dir.mkdir(parents=True)
    path = candidate_dir / "candidate.toml"
    path.write_text(text, encoding="utf-8")
    return path


def prepare_linux_candidate(
    cli_fn, root: Path, bench_ops: Path, bundle: str, *, model: Path, engine_binary: Path, source_args
) -> Path:
    """Prepare a Linux candidate via strict template on bare-metal or local-engine installation on VMs."""
    from inferyard.platforms.identity import environment_snapshot

    bundle_path = bench_ops / "bundles" / f"{bundle}.json"
    results = root / "bench-work" / "results"
    out = bench_ops / "candidate"
    observed = environment_snapshot()
    if not all(observed.get(key) is not None for key in ("profile", "governor", "ac_online")):
        installation = root / "assets" / "linux-installation.json"
        if not installation.is_file():
            cli_fn(
                [
                    "engine",
                    "init-installation",
                    "--family",
                    "llama-cpp",
                    "--executable",
                    str(engine_binary),
                    "--out",
                    str(installation),
                ]
            )
        cli_fn(
            [
                "config",
                "create",
                "--installation",
                str(installation),
                "--model",
                str(model),
                "--context-size",
                "4096",
                "--bundle",
                str(bundle_path),
                "--results",
                str(results),
                "--out",
                str(out),
                *source_args,
            ]
        )
        candidate_path = out / "candidate.toml"
        # Cloud Linux VMs omit ACPI profile/governor/power_supply sysfs nodes.
        # Mirror Studio E2E's explicit admission policy so preflight accepts the VM
        # while still recording all observed differences.
        from inferyard.config.toml_writer import render

        doc = tomllib.loads(candidate_path.read_text(encoding="utf-8"))
        doc["conditions"]["environment_admission"] = {
            "definition": "environment-admission.v2",
            "required_fields": [],
        }
        candidate_path.write_text(render(doc), encoding="utf-8")
        return candidate_path
    assets = bench_ops / "assets" / "local-model"
    cli_fn(
        [
            "config",
            "assets",
            "--model",
            str(model),
            "--engine",
            str(engine_binary),
            "--out",
            str(assets),
        ]
    )
    return fill_linux_template(
        bench_ops / "configs" / "linux.example.toml",
        bench_ops,
        bundle=bundle,
        assets=assets,
        results=results,
    )

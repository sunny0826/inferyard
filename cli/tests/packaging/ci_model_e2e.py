"""Full-chain model e2e: run the real CLI against a live Prism llama-server and
assert the workspace layout contract on macOS, Windows and Linux.

The script is the single entry used by both local pre-flight and CI: it never
downloads anything itself (assets arrive as arguments), starts the service the
way the operator guide prescribes (external process, exact frozen arguments),
then drives init -> device-check -> platform preparation -> bind -> run ->
report for two bundles against the same service: zh-smoke (24 quality-scored
cases spanning all 6 categories) and zh-svg-pelican (the SVG gallery case). It
asserts the two-directory layout (bench-ops preparation, bench-work holding only
the runs and one studio.json), validates that Studio document against the CLI's
exported schema, verifies the real scoring pipeline end to end (pass/fail
quality states and the dashboard denominator), and finally proves the saved
document is unchanged after deleting both bench-ops directories.
"""

import argparse
import hashlib
import json
import os
import platform
import shutil
import subprocess
import sys
import tarfile
import time
import tomllib
import urllib.request
import zipfile
from pathlib import Path

from jsonschema import Draft202012Validator

from linux_candidate import prepare_linux_candidate
from workspace_layout import assert_workspace, slice_smoke_bundle

SMOKE_BUNDLE = "zh-smoke"
SVG_BUNDLE = "zh-svg-pelican"
DEFAULT_SMOKE_CASES = 6


def cli(args, *, check=True):
    """Run the inferyard CLI through the current interpreter and return parsed stdout."""
    completed = subprocess.run(
        [sys.executable, "-m", "inferyard", *args],
        capture_output=True,
        text=True,
        check=False,
    )
    if check and completed.returncode != 0:
        raise SystemExit(
            f"inferyard {' '.join(args)} failed with {completed.returncode}\n"
            f"stdout: {completed.stdout.strip()}\n"
            f"stderr: {completed.stderr.strip()}"
        )
    payload = json.loads(completed.stdout) if completed.stdout.strip() else None
    return completed.returncode, payload


def wait_health(url, timeout_seconds=120.0):
    deadline = time.monotonic() + timeout_seconds
    while time.monotonic() < deadline:
        try:
            with urllib.request.urlopen(f"{url}/health", timeout=5) as response:
                if json.load(response).get("status") == "ok":
                    return
        except OSError, ValueError:
            pass
        time.sleep(1.0)
    raise SystemExit(f"service at {url} did not become healthy in {timeout_seconds}s")


def extract_engine(archive, destination):
    destination.mkdir(parents=True, exist_ok=True)
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as bundle:
            bundle.extractall(destination)
    else:
        with tarfile.open(archive, "r:gz") as bundle:
            bundle.extractall(destination)
    servers = sorted(destination.rglob("llama-server*"))
    servers = [path for path in servers if path.is_file() and path.stem == "llama-server"]
    if len(servers) != 1:
        raise SystemExit(f"expected exactly one llama-server binary, found {servers}")
    binary = servers[0].resolve()
    subprocess.run(
        [str(binary), "--version"],
        cwd=binary.parent,
        capture_output=True,
        timeout=180,
        check=True,
    )
    return binary


def read_candidate(path):
    data = tomllib.loads(path.read_text(encoding="utf-8"))
    engine = data["engine"]
    binary = engine.get("binary_path")
    cwd = engine.get("working_directory")
    env = engine.get("environment") or {}
    if binary is None:
        inst = json.loads(Path(engine["installation_path"]).read_text(encoding="utf-8"))
        binary = inst["installation"]["executable"]
        cwd = cwd or inst["installation"].get("working_directory")
    return binary, engine["startup_args"], data["endpoint"]["url"], cwd, env, engine.get("adapter")


def prepare_runtime(root, preflight, engine_archive, runtime_archive):
    """Windows only: prepare the frozen runtime once, shared by both candidates."""
    recommended = json.loads(preflight.read_text(encoding="utf-8"))["recommendation"]["selected"][
        "mode"
    ]
    if recommended == "cpu":
        profile = "prism-b10743-adfffbe-win-cpu-x64"
    elif recommended == "cuda":
        profile = "prism-b10743-adfffbe-win-cuda-12.4-x64"
        if runtime_archive is None:
            raise SystemExit(
                "preflight recommends cuda; pass --runtime-archive with the "
                "cudart-llama-bin-win-cuda-12.4-x64.zip archive"
            )
    else:
        raise SystemExit(f"unsupported recommended runtime mode: {recommended}")
    assets = root / "assets"
    assets.mkdir(parents=True, exist_ok=True)
    prepare_args = [
        "runtime",
        "prepare",
        "--profile",
        profile,
        "--archive",
        str(engine_archive.resolve()),
        "--out",
        str(assets / "runtime"),
    ]
    if recommended == "cuda":
        prepare_args += ["--runtime-archive", str(runtime_archive.resolve())]
    cli(prepare_args)
    return assets / "runtime" / "runtime-receipt.json"


def prepare_candidate(root, bench_ops, bundle, *, preflight, model, engine_binary, model_source):
    bundle_path = bench_ops / "bundles" / f"{bundle}.json"
    results = root / "bench-work" / "results"
    system = platform.system()
    out = bench_ops / "candidate"
    source_args = ["--model-source", str(model_source)] if model_source else []
    if system == "Darwin":
        cli(
            [
                "config",
                "create",
                "--preflight",
                str(preflight),
                "--engine",
                str(engine_binary),
                "--bundle",
                str(bundle_path),
                "--results",
                str(results),
                "--out",
                str(out),
                *source_args,
            ]
        )
        return out / "candidate.toml"
    if system == "Windows":
        cli(
            [
                "config",
                "create",
                "--preflight",
                str(preflight),
                "--runtime-receipt",
                str(root / "assets" / "runtime" / "runtime-receipt.json"),
                "--bundle",
                str(bundle_path),
                "--results",
                str(results),
                "--out",
                str(out),
                *source_args,
            ]
        )
        return out / "candidate.toml"
    if system == "Linux":
        return prepare_linux_candidate(
            cli,
            root,
            bench_ops,
            bundle,
            model=model,
            engine_binary=engine_binary,
            source_args=source_args,
        )
    raise SystemExit(f"unsupported platform {system}")


def assert_scoring(document, smoke_cases):
    """Prove the real scoring pipeline ran on real model output, not just wiring."""
    smoke = next(run for run in document["runs"] if len(run["requests"]) == smoke_cases)
    svg = next(run for run in document["runs"] if len(run["requests"]) == 1)
    quality = smoke["dashboard"]["quality"]
    if quality["denominator"] != smoke_cases or quality["complete"] is not True:
        raise SystemExit(f"smoke quality denominator incomplete: {quality}")
    states = [row["quality"] for row in smoke["requests"]]
    if any(state not in ("pass", "fail") for state in states):
        raise SystemExit(f"smoke cases were not quality-scored: {sorted(set(states))}")
    if any(row["state"] != "completed" for row in smoke["requests"]):
        raise SystemExit("smoke run contains requests that did not complete")
    if quality["numerator"] != states.count("pass"):
        raise SystemExit(
            f"dashboard numerator {quality['numerator']} != pass count {states.count('pass')}"
        )
    if svg["requests"][0]["quality"] != "not_applicable":
        raise SystemExit("svg run lost its not_applicable score")
    if len(document["runs"]) != 2:
        raise SystemExit("Studio document must hold exactly the two measured runs")
    return {
        "pass": states.count("pass"),
        "fail": states.count("fail"),
        "denominator": quality["denominator"],
    }


def validate_studio(report):
    """Validate the saved document against the schema the CLI itself exports."""
    _, schema = cli(["--schema", "studio_report"])
    raw = (report / "studio.json").read_bytes()
    document = json.loads(raw)
    Draft202012Validator(schema).validate(document)
    return document, hashlib.sha256(raw).hexdigest()


def run_leg(bench_ops, candidate, *, pid, url):
    """Bind the shared live service and execute one bundle end to end."""
    _, bound = cli(
        [
            "config",
            "bind",
            "--candidate",
            str(candidate),
            "--pid",
            str(pid),
            "--endpoint",
            url,
            "--out",
            str(bench_ops / "bound" / "service-1"),
        ]
    )
    if bound["status"] != "prepared":
        raise SystemExit(f"bind failed: {bound['status']}")
    _, run = cli(["run", "--config", str(bench_ops / "bound" / "service-1" / "config.toml")])
    if run["status"] != "finished" or run["completeness"] != "complete":
        raise SystemExit(f"run failed: {run['status']} / {run['completeness']}")
    return Path(run["evidence_dir"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--model", type=Path, required=True)
    parser.add_argument("--engine-archive", type=Path, required=True)
    parser.add_argument(
        "--runtime-archive",
        type=Path,
        help="cudart archive required when the Windows preflight recommends cuda",
    )
    parser.add_argument(
        "--model-source",
        type=Path,
        help=(
            "remote_model_source record from `model acquire`; passed to config create "
            "(macOS and Windows legs only; the Linux leg uses config assets without lineage)"
        ),
    )
    parser.add_argument(
        "--smoke-cases",
        type=int,
        default=DEFAULT_SMOKE_CASES,
        help="number of balanced zh-smoke cases to execute (default: 6; pass 24 for full bundle)",
    )
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()

    root = args.out.resolve()
    if root.exists():
        raise SystemExit(f"--out must not exist: {root}")
    root.mkdir(parents=True)
    bench_ops_smoke = root / "bench-ops-smoke"
    bench_ops_svg = root / "bench-ops-svg"
    bench_work = root / "bench-work"

    _, smoke_init = cli(["init", "--out", str(bench_ops_smoke), "--bundle", SMOKE_BUNDLE])
    smoke_bundle_path = bench_ops_smoke / "bundles" / f"{SMOKE_BUNDLE}.json"
    smoke_cases = slice_smoke_bundle(smoke_bundle_path, args.smoke_cases)
    cli(["bundles", "verify", str(smoke_bundle_path)])
    _, _ = cli(["init", "--out", str(bench_ops_svg), "--bundle", SVG_BUNDLE])
    preflight = bench_ops_smoke / "preflight" / "device-1" / "device-preflight.json"
    _, _ = cli(
        [
            "device-check",
            "--model",
            str(args.model),
            "--out",
            str(preflight.parent),
            "--json",
        ]
    )
    if smoke_init["status"] != "prepared":
        raise SystemExit(f"init failed: {smoke_init['status']}")

    engine_binary = (
        extract_engine(args.engine_archive, root / "assets" / "engine")
        if platform.system() != "Windows"
        else None
    )
    if platform.system() == "Windows":
        prepare_runtime(root, preflight, args.engine_archive, args.runtime_archive)
    smoke_candidate = prepare_candidate(
        root,
        bench_ops_smoke,
        SMOKE_BUNDLE,
        preflight=preflight,
        model=args.model,
        engine_binary=engine_binary,
        model_source=args.model_source,
    )
    svg_candidate = prepare_candidate(
        root,
        bench_ops_svg,
        SVG_BUNDLE,
        preflight=preflight,
        model=args.model,
        engine_binary=engine_binary,
        model_source=args.model_source,
    )
    identity = read_candidate(smoke_candidate)
    if identity != read_candidate(svg_candidate):
        raise SystemExit("candidates disagree on the frozen service identity")

    binary, startup_args, url, service_cwd, service_env, adapter = identity
    popen_env = {**os.environ, **service_env} if service_env else None
    server_log = (root / "server.log").open("w", encoding="utf-8")
    try:
        service = subprocess.Popen(
            [binary, *startup_args],
            cwd=service_cwd,
            env=popen_env,
            stdout=server_log,
            stderr=subprocess.STDOUT,
        )
        try:
            wait_health(url)
            smoke_dir = run_leg(bench_ops_smoke, smoke_candidate, pid=service.pid, url=url)
            svg_dir = run_leg(bench_ops_svg, svg_candidate, pid=service.pid, url=url)
            cli(
                [
                    "report",
                    "--runs",
                    str(smoke_dir),
                    str(svg_dir),
                    "--out",
                    str(bench_work / "report"),
                ]
            )
            document, studio_sha256 = validate_studio(bench_work / "report")
            workspace_files = assert_workspace(
                bench_work,
                [smoke_dir, svg_dir],
                include_safety_checks=(adapter == "local_openai_v1"),
            )
            quality = assert_scoring(document, smoke_cases)
        finally:
            service.terminate()
            try:
                service.wait(timeout=30)
            except subprocess.TimeoutExpired:
                service.kill()
    finally:
        server_log.close()

    shutil.rmtree(bench_ops_smoke)
    shutil.rmtree(bench_ops_svg)
    unchanged = hashlib.sha256((bench_work / "report/studio.json").read_bytes()).hexdigest()
    if unchanged != studio_sha256:
        raise SystemExit("studio.json changed after bench-ops cleanup")

    summary = {
        "platform": f"{platform.system()}-{platform.machine()}",
        "smoke_run_dir": smoke_dir.name,
        "svg_run_dir": svg_dir.name,
        "smoke_quality": quality,
        "workspace_files": workspace_files,
        "studio_json_sha256": studio_sha256,
        "schema_validated": True,
        "studio_json_unchanged_after_cleanup": True,
        "bench_ops_deleted": True,
    }
    print(json.dumps(summary, ensure_ascii=False))
    return 0


if __name__ == "__main__":
    sys.exit(main())

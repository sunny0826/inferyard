#!/usr/bin/env python3
"""Compile a Go test binary once and run its top-level tests across parallel OS processes."""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor, as_completed
from dataclasses import dataclass
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import threading
import time

TEST_NAME_RE = re.compile(r"^Test\S+$")


@dataclass(frozen=True)
class ShardSpec:
    index: int
    total: int


@dataclass(frozen=True)
class BatchResult:
    tests: tuple[str, ...]
    returncode: int
    elapsed: float
    output: str


def parse_shard(raw: str) -> ShardSpec:
    parts = raw.split("/")
    if len(parts) != 2:
        raise ValueError(f"invalid --shard {raw!r}, expected INDEX/TOTAL")
    index, total = int(parts[0]), int(parts[1])
    if total < 1 or index < 1 or index > total:
        raise ValueError(f"invalid --shard {raw!r}, must satisfy 1 <= INDEX <= TOTAL")
    return ShardSpec(index=index, total=total)


def parse_listed_tests(stdout: str) -> list[str]:
    names = [line.strip() for line in stdout.splitlines() if TEST_NAME_RE.match(line.strip())]
    return sorted(set(names))


def select_shard(tests: list[str], shard: ShardSpec) -> list[str]:
    return [name for idx, name in enumerate(tests) if idx % shard.total == (shard.index - 1)]


def build_batches(tests: list[str], batch_size: int) -> list[tuple[str, ...]]:
    if batch_size < 1:
        raise ValueError("batch_size must be >= 1")
    return [tuple(tests[i : i + batch_size]) for i in range(0, len(tests), batch_size)]


def build_run_pattern(tests: tuple[str, ...]) -> str:
    return f"^({'|'.join(tests)})$"


def filter_other_packages(listed: list[str], excluded_import_path: str) -> list[str]:
    seen: set[str] = set()
    out: list[str] = []
    for pkg in listed:
        pkg = pkg.strip()
        if not pkg or pkg == excluded_import_path or pkg in seen:
            continue
        seen.add(pkg)
        out.append(pkg)
    return out


def resolve_package_meta(
    go_bin: str, work_dir: Path, package: str, env: dict[str, str]
) -> tuple[str, Path]:
    proc = subprocess.run(
        [go_bin, "list", "-f", "{{.ImportPath}}\n{{.Dir}}", package],
        cwd=work_dir,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"go list {package} failed:\n{proc.stderr or proc.stdout}")
    lines = [line.strip() for line in proc.stdout.splitlines() if line.strip()]
    if len(lines) < 2:
        raise RuntimeError(f"unexpected go list output for {package}: {proc.stdout!r}")
    return lines[0], Path(lines[1])


def run_other_packages(
    go_bin: str,
    work_dir: Path,
    patterns: list[str],
    excluded_import_path: str,
    race: bool,
    timeout: str,
    env: dict[str, str],
) -> int:
    list_proc = subprocess.run(
        [go_bin, "list", *patterns],
        cwd=work_dir,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if list_proc.returncode != 0:
        print(list_proc.stdout + list_proc.stderr, file=sys.stderr)
        return list_proc.returncode
    other_pkgs = filter_other_packages(list_proc.stdout.splitlines(), excluded_import_path)
    if not other_pkgs:
        return 0
    cmd = [go_bin, "test"]
    if race:
        cmd.append("-race")
    cmd.extend([*other_pkgs, "-count=1", "-timeout", timeout])
    proc = subprocess.run(cmd, cwd=work_dir, env=env, check=False)
    return proc.returncode


def compile_test_binary(
    go_bin: str, work_dir: Path, package: str, bin_path: Path, race: bool, env: dict[str, str]
) -> float:
    started = time.monotonic()
    cmd = [go_bin, "test"]
    if race:
        cmd.append("-race")
    cmd.extend(["-c", "-o", str(bin_path), package])
    proc = subprocess.run(cmd, cwd=work_dir, env=env, capture_output=True, text=True, check=False)
    if proc.returncode != 0:
        raise RuntimeError(f"compiling {package} test binary failed:\n{proc.stdout}{proc.stderr}")
    return time.monotonic() - started


def list_tests_from_binary(bin_path: Path, pkg_dir: Path, env: dict[str, str]) -> list[str]:
    proc = subprocess.run(
        [str(bin_path), "-test.list", "^Test"],
        cwd=pkg_dir,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(f"listing tests from {bin_path} failed:\n{proc.stdout}{proc.stderr}")
    return parse_listed_tests(proc.stdout)


def run_batch(
    bin_path: Path,
    pkg_dir: Path,
    tests: tuple[str, ...],
    timeout: str,
    env: dict[str, str],
    stop_event: threading.Event,
) -> BatchResult:
    if stop_event.is_set():
        return BatchResult(tests=tests, returncode=0, elapsed=0.0, output="")
    started = time.monotonic()
    cmd = [
        str(bin_path),
        f"-test.run={build_run_pattern(tests)}",
        "-test.count=1",
        f"-test.timeout={timeout}",
    ]
    proc = subprocess.run(cmd, cwd=pkg_dir, env=env, capture_output=True, text=True, check=False)
    output = f"{proc.stdout}{proc.stderr}"
    returncode = proc.returncode
    if returncode == 0 and "testing: warning: no tests to run" in output:
        returncode = 1
        output = f"{output}\nERROR: test batch matched zero tests: {', '.join(tests)}\n"
    if returncode != 0:
        stop_event.set()
    return BatchResult(
        tests=tests, returncode=returncode, elapsed=time.monotonic() - started, output=output
    )


def execute_batches(
    bin_path: Path,
    pkg_dir: Path,
    batches: list[tuple[str, ...]],
    workers: int,
    timeout: str,
    env: dict[str, str],
) -> list[BatchResult]:
    stop_event = threading.Event()
    failures: list[BatchResult] = []
    with ThreadPoolExecutor(max_workers=min(workers, len(batches))) as pool:
        futures = [
            pool.submit(run_batch, bin_path, pkg_dir, batch, timeout, env, stop_event)
            for batch in batches
        ]
        for fut in as_completed(futures):
            res = fut.result()
            if res.returncode != 0:
                failures.append(res)
    return failures


def build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--dir", type=Path, default=Path("."), help="Go module directory")
    parser.add_argument("--package", required=True, help="Go package path (e.g. ./internal/pages)")
    parser.add_argument(
        "--also-test",
        action="append",
        default=[],
        help="Additional Go package patterns to run via go test (excluding --package)",
    )
    parser.add_argument("--race", action="store_true", help="Enable Go race detector")
    parser.add_argument("--shard", default="1/1", help="Deterministic shard INDEX/TOTAL")
    parser.add_argument("--batch-size", type=int, default=4, help="Top-level tests per OS process")
    parser.add_argument("--workers", type=int, default=0, help="Parallel OS processes (0=auto)")
    parser.add_argument("--timeout", default="10m", help="Per-batch Go test timeout")
    parser.add_argument("--go-bin", default="go", help="Go executable name or path")
    return parser


def main(argv: list[str] | None = None) -> int:
    args = build_parser().parse_args(argv)
    shard = parse_shard(args.shard)
    workers = args.workers if args.workers > 0 else max(1, os.cpu_count() or 2)
    work_dir = args.dir.resolve()
    env = dict(os.environ)
    if args.race:
        env["CGO_ENABLED"] = "1"

    total_started = time.monotonic()
    import_path, pkg_dir = resolve_package_meta(args.go_bin, work_dir, args.package, env)
    if args.also_test:
        other_rc = run_other_packages(
            args.go_bin, work_dir, args.also_test, import_path, args.race, args.timeout, env
        )
        if other_rc != 0:
            return other_rc

    bin_name = "pkg.test.exe" if os.name == "nt" else "pkg.test"
    with tempfile.TemporaryDirectory(prefix="go-test-par-") as tmpdir:
        bin_path = Path(tmpdir) / bin_name
        compile_sec = compile_test_binary(
            args.go_bin, work_dir, args.package, bin_path, args.race, env
        )
        all_tests = list_tests_from_binary(bin_path, pkg_dir, env)
        selected = select_shard(all_tests, shard)
        if not selected:
            print(
                f"ERROR: empty test shard {shard.index}/{shard.total} for {args.package}",
                file=sys.stderr,
            )
            return 1
        batches = build_batches(selected, args.batch_size)
        run_started = time.monotonic()
        failures = execute_batches(bin_path, pkg_dir, batches, workers, args.timeout, env)
        run_sec = time.monotonic() - run_started

    if failures:
        race_flag = " -race" if args.race else ""
        for fail in failures:
            pattern = build_run_pattern(fail.tests)
            print(f"\nFAIL batch ({', '.join(fail.tests)}):", file=sys.stderr)
            print(fail.output.rstrip(), file=sys.stderr)
            print(
                f"Repro: go test{race_flag} {args.package} -run '{pattern}' -count=1",
                file=sys.stderr,
            )
        return 1

    total_sec = time.monotonic() - total_started
    mode = "race" if args.race else "fast"
    print(
        f"PASS {args.package} ({mode}): {len(selected)}/{len(all_tests)} tests "
        f"({len(batches)} batches, {min(workers, len(batches))} workers, shard {shard.index}/{shard.total}) "
        f"in {total_sec:.1f}s (compile {compile_sec:.1f}s, run {run_sec:.1f}s)"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())

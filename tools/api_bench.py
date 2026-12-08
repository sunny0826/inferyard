"""Score a hosted OpenAI-compatible chat model on a benchmark bundle with the real scorer.

Quick cross-model comparison only: answers are NOT sealed evidence. Run from ``cli/``:

    export MY_KEY=...   # the key is read from this env var, never from argv
    mise exec -- uv run --frozen python ../tools/api_bench.py \
        --base-url https://api.example.com/v1 --model some-model --api-key-env MY_KEY
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import time
import urllib.error
import urllib.request
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

from inferyard.analysis.scoring import score_case
from inferyard.bundles.registry import bundle_bytes, catalog_entry

type Json = str | int | float | bool | None | list[Json] | dict[str, Json]
type Obj = dict[str, Json]

RETRY_STATUS = {408, 409, 425, 429, 500, 502, 503, 504}
THINK_BLOCK = re.compile(r"<think>.*?</think>", re.DOTALL)


def parse_args(argv: list[str]) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--base-url", required=True, help="API root, e.g. https://host/v1 (POSTs to /chat/completions)")
    p.add_argument("--model", required=True)
    p.add_argument("--api-key-env", required=True, help="name of the env var holding the API key")
    p.add_argument("--bundle", default="zh-core", help="registered bundle name or local bundle JSON path")
    p.add_argument("--reasoning", action="store_true", help="use the bundle's larger reasoning token budget")
    p.add_argument("--max-tokens", type=int, default=None, help="override completion token budget")
    p.add_argument("--temperature", type=float, default=0.0)
    p.add_argument("--extra-body", default="{}", help='JSON merged into the request, e.g. \'{"enable_thinking":false}\'')
    p.add_argument("--concurrency", type=int, default=4)
    p.add_argument("--timeout", type=float, default=300.0)
    p.add_argument("--retries", type=int, default=4)
    p.add_argument("--limit", type=int, default=None, help="only run the first N cases (smoke check)")
    p.add_argument("--out", type=Path, default=None, help="write per-case answers and scores as JSONL")
    return p.parse_args(argv)


def load_bundle(name: str) -> Obj:
    path = Path(name)
    raw = path.read_bytes() if path.suffix == ".json" and path.exists() else bundle_bytes(name)
    bundle: Obj = json.loads(raw.decode("utf-8"))
    return bundle


def token_budget(args: argparse.Namespace) -> int:
    """Budget precedence: --max-tokens, then the catalog's execution_hints, then 1024."""
    if args.max_tokens is not None:
        return int(args.max_tokens)
    entry = catalog_entry(args.bundle) or {}
    hints = entry.get("execution_hints")
    hints = hints if isinstance(hints, dict) else {}
    key = "reasoning_max_tokens" if args.reasoning else "default_max_tokens"
    value = hints.get(key)
    return int(value) if isinstance(value, int) else 1024


def request_once(args: argparse.Namespace, key: str, prompt: str, budget: int) -> tuple[str, str | None]:
    body: Obj = {
        "model": args.model,
        "messages": [{"role": "user", "content": prompt}],
        "temperature": args.temperature,
        "max_tokens": budget,
        "stream": False,
    }
    body.update(json.loads(args.extra_body))
    req = urllib.request.Request(  # noqa: S310 - user-supplied API root is the point of this tool
        args.base_url.rstrip("/") + "/chat/completions",
        data=json.dumps(body).encode("utf-8"),
        headers={"Content-Type": "application/json", "Authorization": f"Bearer {key}"},
        method="POST",
    )
    with urllib.request.urlopen(req, timeout=args.timeout) as resp:  # noqa: S310
        payload = json.loads(resp.read().decode("utf-8"))
    choice = payload["choices"][0]
    content = choice.get("message", {}).get("content") or ""
    return THINK_BLOCK.sub("", content).strip(), choice.get("finish_reason")


def ask(args: argparse.Namespace, key: str, prompt: str, budget: int) -> tuple[str, str | None, str | None]:
    """Return (answer, finish_reason, error). Retries transient HTTP and network failures."""
    error = "unknown"
    for attempt in range(args.retries + 1):
        try:
            answer, finish = request_once(args, key, prompt, budget)
            return answer, finish, None
        except urllib.error.HTTPError as exc:
            error = f"http_{exc.code}"
            if exc.code not in RETRY_STATUS:
                return "", None, error
        except (urllib.error.URLError, TimeoutError, KeyError, IndexError, json.JSONDecodeError) as exc:
            error = type(exc).__name__
        time.sleep(min(2.0**attempt, 30.0))
    return "", None, error


def run_case(args: argparse.Namespace, key: str, bundle: Obj, case: Obj, budget: int) -> Obj:
    policy = bundle["answer_policy"]
    answer, finish, error = ask(args, key, str(case["prompt"]), budget)
    if error is not None:
        return {"case_id": case["case_id"], "category": case["category"], "answer": "", "error": error, "state": "error"}
    score = score_case(case, answer, policy, finish_reason=finish)
    failed = [r["rule"] for r in score["rule_results"] if not r["passed"]]
    return {
        "case_id": case["case_id"], "category": case["category"], "answer": answer,
        "finish_reason": finish, "state": score["quality_state"], "failed_rules": failed,
    }


def summarize(rows: list[Obj]) -> None:
    by_cat: dict[str, list[Obj]] = defaultdict(list)
    for row in rows:
        by_cat[str(row["category"])].append(row)
    total = 0
    for cat in sorted(by_cat):
        passed = sum(1 for r in by_cat[cat] if r["state"] == "pass")
        total += passed
        print(f"{cat:<16}{passed:>3} / {len(by_cat[cat])}")
    errors = sum(1 for r in rows if r["state"] == "error")
    print(f"{'TOTAL':<16}{total:>3} / {len(rows)}  ({total / len(rows):.1%}); request errors: {errors}")
    for row in rows:
        if row["state"] != "pass":
            detail = row.get("error") or ",".join(map(str, row.get("failed_rules") or []))[:80]
            print(f"  FAIL {row['case_id']}: {detail}")


def main(argv: list[str]) -> int:
    args = parse_args(argv)
    key = os.environ.get(args.api_key_env, "")
    if not key:
        print(f"env var {args.api_key_env} is empty or unset", file=sys.stderr)
        return 2
    bundle = load_bundle(args.bundle)
    cases: list[Obj] = [c for c in bundle["cases"] if isinstance(c, dict)]
    cases = cases[: args.limit] if args.limit else cases
    budget = token_budget(args)
    print(f"model={args.model} bundle={bundle.get('bundle_id')} cases={len(cases)} max_tokens={budget}", file=sys.stderr)
    with ThreadPoolExecutor(max_workers=max(1, args.concurrency)) as pool:
        rows = list(pool.map(lambda c: run_case(args, key, bundle, c, budget), cases))
    summarize(rows)
    if args.out:
        args.out.write_text("\n".join(json.dumps(r, ensure_ascii=False) for r in rows) + "\n", encoding="utf-8")
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))

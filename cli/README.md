# InferYard CLI

English | [中文](README.zh-CN.md)

`inferyard` is the command-line execution subproject of
[InferYard Studio](../README.md). Studio provides the desktop interface and
manages model services; it invokes `inferyard` to run frozen task sets against
local models, record answer, request latency, and resource evidence, and project the
`studio.json` report displayed in Studio. Quality, request latency, and memory are
reported separately; when comparison preconditions are not met, the CLI explains
why instead of producing a single composite score.

## Install

Requires Python 3.15 (managed automatically by `uv`) and `uv >= 0.13.6`:

```bash
uv tool install --managed-python --python 3.15 inferyard
inferyard --versions
inferyard --help
```

To upgrade an existing installation:

```bash
uv tool upgrade inferyard
```

## Quick command reference

| Command | Purpose |
| --- | --- |
| `inferyard init --out DIR` | Export a starter workspace and task sets (default catalog task sets, or repeatable `--bundle <name\|path>` for registered or local JSON task sets) |
| `inferyard bundles list\|verify` | List registered task sets in `benchmarks/` or verify a local task set JSON file/directory |
| `inferyard catalog list\|recommend\|verify\|refresh\|pending\|plan-matrix\|import-evidence\|add` | Inspect, verify, and curate the unified `models/catalog.json` model catalog (`catalog add` auto-probes ModelScope mirrors and supports `--mirror-source` / `--no-mirror-probe`), compute 5-tier hardware-fit recommendations, plan pending benchmark matrices, and import verified evidence |
| `inferyard device-check --json` | Read-only hardware preflight and benchmark-backed starter recommendation (`mlx-lm`, `vllm-metal`, `llama.cpp`, `NInfer`, `PolyStrata`) |
| `inferyard engine prepare-polystrata` | Automated local PolyStrata setup (supports `--engine-only --prebuilt-source` for pure engine runtime without models, or full setup) |
| `inferyard engine prepare-strata` | Install the official Strata Terminal and q4_lite engine component with SHA-256 verification, signed-feed check, and `installation.json` (no model downloads) |
| `inferyard engine prepare` / `engine prepare-venv` / `engine check` | Prepare a managed binary archive or Python venv engine (`mlx-lm` / `vLLM`, writing `.inferyard-managed-engine.json`), or verify a local engine / `installation.json` read-only |
| `inferyard engine detect` / `engine init-installation` | Detect local engine binaries/venvs and generate a validated `installation.json` |
| `inferyard model acquire` / `model resolve` / `model acquire-polystrata` | Resolve or download pinned HF/ModelScope models (GGUF, `.ninfer`, directory models), or acquire a PolyStrata Pack model using an installed engine (`--output jsonl`) |
| `inferyard assets scan` | Read-only scan of local model and engine directories (including self-contained `installation.json` engines; optional `--include-engine-meta`) |
| `inferyard serve prepare` | Generate a loopback `serve-plan.json` (`serve_plan` schema) to launch a local OpenAI-compatible model service without creating a benchmark task (`--model`, `--installation \| --engine \| --runtime-receipt`, `--context-size`, `--port`, `--out`, `--json`) |
| `inferyard service discover` | Read-only discovery of running loopback inference services (`/health`, `/v1/models`) |
| `inferyard join <CODE>` | Pair this machine with an InferYard Studio mTLS 1.3 Hub using a one-time 6-digit code via zero-IP LAN auto-discovery (with optional `--hub`, `--ca-sha256`, `--code`, `--state-dir`, `--no-autostart`, `--source-hint`) |
| `inferyard agent run\|install-autostart\|uninstall-autostart` | Run the resident stdlib-`ssl` mTLS 1.3 remote node agent (control RPCs, cooperative `cancel.json` benchmark jobs, no-auto-restart service supervisor, on-demand loopback tunnels) or manage user-level autostart; the agent upgrades its own uv tool install on Studio request and re-execs in place |
| `inferyard plan` | Preview (`--dry-run`) or freeze an experiment plan, including `--preset context-speed` for `zh-context-speed` |
| `inferyard matrix run` | Run an unattended engine × model × context × flag-variant matrix on this machine from a `matrix_plan` JSON (`--plan`, `--out`): per-trial host preflight, optional smoke gate, service start/stop, verified `studio.json`, and `matrix-summary.json`; rerun with the same `--out` to resume |
| `inferyard mcp` | Serve matrix tools (`schema`, `matrix_validate`, `matrix_start`, `matrix_status`) to a local agent over MCP stdio; `matrix_start` runs in the background and survives the client |
| `inferyard worker --stdio` | Run a persistent pre-warmed CLI worker over stdio (used by Studio `WorkerPool`) or an auto-expiring local Unix-socket daemon (`--daemon-sock`) |
| `inferyard probe` / `run` / `resume` | Probe a bound service, run a serial or planned benchmark, or resume unexecuted cases |
| `inferyard verify` / `report` / `speed-results` | Verify sealed runs offline, build a combined `studio.json` report, or read verified long-context speed batch results |
| `inferyard compare` / `compare-engines` | Compare frozen trial evidence or multi-block engine comparison batches offline |
| `inferyard --schema <kind>` / `--versions` | Export active JSON Schemas (`schema_version = 3`) or runtime/dependency versions |

## Start from the terminal

1. Install `inferyard`, initialize a workspace (`inferyard init --out DIR`), and run the device preflight (`inferyard device-check --json`).
2. Create a benchmark config for your platform, start the declared model service in another terminal, and bind its actual PID and local endpoint.
3. Run `zh-core` (and optionally `zh-svg-pelican`), verify each raw run, and generate a `studio.json` report. If the `zh-core` run is already complete, you can add an optional `zh-svg-pelican` run later.
4. Open `studio.json` in Studio. For handoff, copy the sealed runs along with the report (or produce a redacted evidence bundle with `inferyard public package`).

The desktop workflow starts on **Overview** ([Studio first-launch guide](../studio/README.md#pages-and-first-launch)). Studio automatically prepares the local runtime environment (or reuses and upgrades an existing CLI) and manages services it starts.

## Read more

[InferYard Studio](../README.md) · [Studio guide](../studio/README.md) ·
[Task sets](../benchmarks/README.md) ·
[Contributing](CONTRIBUTING.md) · [Changelog](CHANGELOG.md)

Run CLI development commands from `cli/` in this monorepo; root `mise` tasks
already enter that directory. Licensed under [MIT](LICENSE).

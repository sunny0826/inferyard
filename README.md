<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-mark-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo-mark-light.svg">
    <img src="assets/logo-mark-light.svg" alt="InferYard logo" width="64" height="64">
  </picture>
</p>

# InferYard

[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/inferyard-studio)

English | [中文](README.zh-CN.md)

**Benchmark local LLMs on your own hardware—with reproducible scores, real
resource curves, and every piece of raw evidence preserved.**

> [!WARNING]
> This project is currently under rapid iteration, and every release may introduce breaking changes.

Public leaderboards tell you how a model scored on someone else's cluster, not
how it runs on your desk. InferYard brings deterministic evaluation into a
native desktop app (**InferYard Studio**) powered by its **CLI** execution
subproject: test locally served models against frozen Chinese task sets and
long-context speed workloads, watch CPU, memory, and temperature telemetry in
real time, and inspect recorded answers in the raw runs and timing summaries in Studio.
Results stay on your machine. Frozen rules score the quality tasks.

## What InferYard does

- **Reproducible, rule-based evaluation.** Run frozen, human-reviewed task sets
  on your local models and grade outputs with fixed deterministic rules instead
  of another model's opinion.
- **No magic composite score.** Quality, request latency, output throughput, and CPU/memory/thermal
  telemetry stay separate so you can see real speed-vs-accuracy trade-offs.
  Anything that cannot be measured stays `null` with an explicit reason, never `0`.
- **Evidence you can verify later.** Every answer, timing sample, and system
  reading is saved and sealed on disk for offline verification, then projected
  into clean `studio.json` reports.
- **Native desktop workbench.** [InferYard Studio](studio/README.md) is a
  Go/MyGo native desktop app featuring:
  - **Multi-language UI (i18n):** English and Simplified Chinese (`Follow System` / `English` / `简体中文` in **Settings → Language**, switching live without restart; supports `MYGO_LOCALE` override and macOS bundle localizations).
  - **Desktop UX & self-update:** Light / Dark / Follow System themes with live visual previews, 5 selectable accent color themes (`Slate Cobalt` default), and 5 UI font size presets (`Smaller` / `Small` / `Default` / `Large` / `Larger`), compact icon-driven action buttons with tooltips and preserved accessibility labels, system tray integration with live background status (adaptive monochrome `IY` icon with transparent knockout status dot, hover tooltip, quick-control menu for services, benchmark queue, downloads, and local port mappings, and close-to-tray when enabled in Settings), configurable default model download source (`ModelScope` default / `Hugging Face`), scoped HTTP(S) download proxy, and automatic GitHub Releases update checks with one-click SHA-256 verified self-update.
  - **Hardware-aware downloads & assets:** Benchmark-backed starter recommendations tailored to Apple Silicon, NVIDIA CUDA, AMD ROCm, and CPU / CPU+GPU hybrid machines (surfacing measured `zh-core` scores, decode speed / output throughput, and recommended launch flags across `mlx-lm`, `oMLX`, `vllm-metal`, `llama.cpp`, `NInfer`, and `PolyStrata`), extensible multi-engine catalog with concise engine descriptions and one-click installs (`PolyStrata` prebuilt engine without bundled models, official `Strata` Terminal with signed-feed verification and managed upgrades, `llama.cpp`, `mlx-lm` / `oMLX` / `vLLM` managed Python venvs, `NInfer` CUDA builds), unified **Managed** vs. **Linked** lifecycle tracking with safe inspected uninstall for all Studio-installed engines and downloaded models, Hugging Face & ModelScope mirrors, custom URL resolution (`model resolve`), multi-shard GGUF, `.ninfer` containers, `PolyStrata Pack` models, and directory models with streaming progress and resume, plus multi-root model directories.
  - **Benchmarks & live monitoring:** Automatic CLI version check and automatic CLI upgrade alongside Studio updates (`uv >= 0.13.6`, surfacing an error banner only if the upgrade fails), standard task sets, **Long-Context Speed** testing (`zh-context-speed`: 64K / 128K / 256K), and **Best Config** benchmarking on this machine or a paired remote machine: **Pick Combo** runs candidate engines × models at default settings, promotes the top K into a parameter round, and recommends one engine + model + parameter set (quality first above a speed floor: decode speed when every run reports it, otherwise output throughput), while **Tune Parameters** runs a single `llama.cpp` / `vLLM` / `oMLX` parameter grid (pre-run incompatible/invalid/memory exclusion against the target machine, serial execution with interrupt recovery, pause-and-continue when a remote machine drops, a **Hardware Changed · May Be Stale** badge when the machine's GPU, memory or engine version changes, clickable Run History & Report **Config Batch** badges with direct **View Best Config Batch** actions, and one-click preset saving), an engine status card with direct Web UI link, live **Resource Curves**, in-app notification inbox, OS notifications, and searchable/filterable reports with **Best Config** batch summaries.
  - **Multi-machine remote management, dual-workspace navigation & port mapping:** Connect additional Windows, Linux, or macOS machines to Studio's embedded Ed25519 mTLS 1.3 Hub via zero-IP LAN discovery (`inferyardd node join <code>`) or a single-line first-time setup command (with explicit pairing confirmation, unified local/remote custom machine naming, active online/latency probing, cached offline hardware snapshots, safe removal with optional cached-report cleanup, user-level autostart, and a one-click **Upgrade** for machines whose CLI is older than Studio). Operate paired remote machines with the same **Inference** ⇄ **Benchmark** dual-workspace workflows as **This Machine**: in **Inference**, switch across **Overview** (hardware-aware recommendations), **Models** (direct on-machine Hugging Face/ModelScope downloads, remote model directory management, and a per-machine download directory so Windows machines can keep engines and models off `C:`), **Engines** (platform-filtered engine installs, remote engine update checks, and one-click upgrades), and **Services** (unified engine-first **Start Model Service** parameter drawer, machine-scoped named presets, HTTP readiness & live service process memory + VRAM telemetry, and on-demand `127.0.0.1:1800x/v1` mTLS local port mappings); in **Benchmark**, run **Benchmarks** (unified **New Benchmark** wizard for standard task sets & **Long-Context Speed** executed directly on each machine's loopback `127.0.0.1`, live progress & **Resource Curves**, cooperative cancellation, and offline speed result caching) and inspect **Reports** (automatic v3 `studio.json` export & sync upon remote benchmark completion with side-by-side cross-machine comparison and one-click 2× Retina PNG benchmark image export across four chart styles following the active Studio theme).
  - **Embedded local MCP server & stdio bridge:** Normal Studio runs host a loopback-only (`127.0.0.1`) Streamable HTTP MCP server authenticated with a per-launch Bearer token written to `0600` `mcp-endpoint.json`, plus an `inferyard-studio mcp` stdio bridge for desktop agents. MCP tool calls share the live `core.Service` instance (keeping UI state in sync and allowing long-running jobs to outlive client sessions) with explicit `confirm: true` guards on destructive operations; see [Studio local MCP server](studio/README.md#local-mcp-server).
- **Scriptable CLI subproject.** The [CLI](cli/README.md) subproject
  (`inferyard`) handles preflight checks, host locking, frozen execution,
  evidence sealing, and report projection—invoked automatically by Studio or
  directly from your terminal.

## Getting started

- **Desktop** — Download Studio for your platform from [Releases](https://github.com/sunny0826/inferyard/releases/latest). On macOS, open the `.dmg`, drag `InferYard Studio.app` into `Applications`, and clear the quarantine attribute before first launch (the release build is unsigned):

  ```sh
  xattr -dr com.apple.quarantine /Applications/InferYard\ Studio.app
  ```

  Open Studio (**Overview**): the local runtime environment (`uv >= 0.13.6`, `inferyard`, workspace directories, and hardware check) prepares automatically in a non-blocking strip at the top (with inline workspace/source/proxy controls and cancel/retry), while you can browse recommendations, switch to paired remote machines, or jump straight to the **Benchmark** workspace once ready. See the [first-launch guide](studio/README.md#pages-and-first-launch).
- **Terminal** — Follow the [CLI guide](cli/README.md) to install `inferyard`, start a service with the declared arguments, bind its PID and endpoint, run each task set, and generate a combined report.

## Available task sets

| Task set | What it contains |
| --- | --- |
| `zh-core` | 120 Chinese tasks: instruction following, information extraction, grounded Q&A, math & logic, text classification, and structured output (20 each) |
| `zh-svg-pelican` | 1 animated SVG drawing task. Raw evidence retains the generated output and Studio renders an animated preview without a quality score |
| `zh-smoke` | 24 tasks across all 6 quality categories (4 each) for a quick check |
| `zh-context-speed` | 3 fixed prompts for 64K / 128K / 256K context lengths that measure prefill speed and decode speed without a quality score |

A standard benchmark runs `zh-core` by default (`zh-svg-pelican` is optional and can be selected separately). Every task
set is reviewed by a person before release; see [task sets](benchmarks/README.md).

## Supported platforms

| Platform | Studio UI backend | Benchmark & telemetry scope |
| --- | --- | --- |
| macOS (Apple Silicon, 12+) | Metal | Single and batch runs, PolyStrata / Strata (Metal) & `llama.cpp` / `mlx-lm` / `oMLX` / `vllm-metal`, CPU/process memory/paging and AppleSMC temperature sampling |
| Windows x64 (10/11) | Direct3D 11 (WARP fallback) | PolyStrata / Strata (CUDA/HIP), `llama.cpp`, & `NInfer` serial text runs, native process identity and memory sampling |
| Linux x64 | GTK 3 and OpenGL (CPU fallback) | Single and batch runs, PolyStrata / Strata (CUDA/HIP) & `llama.cpp` / `vLLM`, CPU/memory sampling |

The table describes implementation scope. Automated native desktop UI verification currently runs on macOS (Apple Silicon); native Windows and Linux window interactions are not yet covered by automated UI tests.

## Design principles and boundaries

- **Local first, opt-in sharing.** Models, runs, and reports stay on your
  machine by default. Signing in with GitHub (`inferyard auth login` or Studio
  Settings) is optional and only used when you explicitly share a sealed
  benchmark summary (publicly or anonymously) to the community leaderboard.
- **Controlled service ownership.** Studio starts and stops only the local
  model services it launches (without auto-restarting them) and can bind a
  local service you started yourself after PID and start-time checks.
- **Explicit non-goals.** InferYard does not use a model as a judge, produce a
  single cross-dimension ranking, run a cloud cluster scheduler, or test
  image/audio models.

## Documentation

| Topic | Link |
| --- | --- |
| Download Studio builds | [GitHub Releases](https://github.com/sunny0826/inferyard/releases/latest) |
| Studio pages, i18n, and builds | [Studio guide](studio/README.md) |
| CLI subproject and terminal workflow | [CLI guide](cli/README.md) |
| Frozen task sets | [Task sets](benchmarks/README.md) |
| Bilingual terminology glossary | [Glossary](report/glossary.md) |
| Local monorepo development | [Development commands](tools/README.md) |
| Contributing | [CONTRIBUTING.md](CONTRIBUTING.md) |
| Release history | [Changelog](cli/CHANGELOG.md) |

## Acknowledgments

Thanks to the following projects:

- [PolyStrata](https://github.com/simplexai-labs/PolyStrata)
- [Strata](https://github.com/Niko1221/Strata)
- [llama.cpp](https://github.com/ggml-org/llama.cpp) / [PrismML-Eng/llama.cpp](https://github.com/PrismML-Eng/llama.cpp)
- [mlx-lm](https://github.com/ml-explore/mlx-lm)
- [oMLX](https://github.com/jundot/omlx)
- [vLLM](https://github.com/vllm-project/vllm) / [vllm-metal](https://github.com/vllm-project/vllm-metal)
- [KVMem / NInfer](https://github.com/kvmem/kvmem)
- [MyGo](https://github.com/egoist/mygo) / [onevra](https://github.com/oneo-me/onevra)
- [Dots Engine](https://dotsengine.dev)

## License

[MIT](LICENSE) — except `studio/internal/dots`, which is ported from [Dots Engine](https://dotsengine.dev/license) under [MIT with the Commons Clause](studio/internal/dots/LICENSE).

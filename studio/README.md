<p align="left">
  <img src="resources/icon.png" alt="InferYard Studio icon" width="76" height="76">
</p>

# InferYard Studio

InferYard Studio is a native Go (`1.27.3`) desktop app built on [onevra](https://github.com/oneo-me/onevra) UI components and MyGo `v0.10.0`, with bundled **Geist** typography and **Remix Icon** icons (see [DESIGN.md](../DESIGN.md)). Pages call `core.Service` in-process and invoke the [CLI subproject](../cli/README.md) (`inferyard`) for benchmark execution and `studio.json` report generation.

## Pages and first launch

On macOS, open the downloaded `.dmg` from [Releases](https://github.com/sunny0826/inferyard/releases/latest), drag `InferYard Studio.app` into `Applications`, and clear the quarantine attribute before first launch (the release build is unsigned):

```sh
xattr -dr com.apple.quarantine /Applications/InferYard\ Studio.app
```

1. On first launch (**Services**), choose **Prepare Environment** to set up or reuse `uv` (`>= 0.13.6`), `inferyard`, and the unified workspace directory (`~/.inferyard/workspace`, storing `results/`, `models/`, `engines/`, and `reports/`). After upgrading Studio, an outdated CLI is upgraded automatically in the background, and an error banner is shown only if the CLI upgrade fails.
2. If local assets are missing, open **Library** to inspect your hardware summary and open the **Recommended** tab for benchmark-backed hardware-aware starter setups (with measured `zh-core` scores and decode speed / output throughput across native `mlx-lm` & `vllm-metal` on Apple Silicon, `llama.cpp` & `NInfer` on CUDA / CPU+GPU hybrid machines, and `PolyStrata`), browse the **Models** (GGUF, directory, `.ninfer`, and `PolyStrata Pack`) / **Engines** (one-click standalone engine installs and updates, plus official Strata installers and update feed) tabs, or configure an existing local engine.
3. On **Services**, inspect or start your managed local model service and other discovered local services. Click **Benchmark Service** (or open **Benchmarks** / click `+` beside **Benchmarks**) to select an engine first, then a compatible model and task sets (`zh-core` + `zh-svg-pelican` by default, switch to **Long-Context Speed** / `zh-context-speed` for 64K / 128K / 256K, or switch to **Best Config** to pick the best local engine + model + parameters on `zh-core`), then click **Start Benchmark** (or **Start Best Config**). Studio manages local services it launches and stops them on exit, or binds a running local service after PID/identity checks.
4. Click **View Report** when finished, or navigate between the views in the sidebar (with live service, benchmark queue, download status, and **Settings** docked at the bottom; subpage back navigation sits in the left sidebar header, while the notification bell and update badge sit in the top-right header bar):

| View | What it provides |
| --- | --- |
| **Machine Switcher & Add Machine** *(sidebar top)* | Manage **This Machine** and paired remote machines from the sidebar switcher popover without adding a duplicate primary nav entry: switch active views without disrupting running services, benchmarks, or local port mappings; probe single-machine or all-machine online status & latency (RTT); inspect the unified right-hand **View Machine Specs** drawer (persisted custom display name for both local and remote machines, cached offline hardware/asset snapshots with one-click `inferyard agent run` reconnect command, 4-tile hardware overview, and connection metadata, with an **Upgrade** button when the machine CLI is older than Studio — the machine reinstalls the matching CLI with uv and reconnects, and refuses while benchmarks, services, or downloads are active); remove remote machines safely with active port-mapping impact warnings and an optional local cached-report cleanup checkbox; or click `+` (**Add Remote Machine**) right beside **Current machine** to pair via (1) **CLI Installed (Zero-IP)** (`inferyard join <code>`) or (2) **First-time / Cross-Subnet** single-line bootstrap commands (`/<code>`). Quitting Studio closes only the local Hub and local port mappings without stopping remote workloads |
| **Benchmarks** (`+`) | Unified local and remote **Active & Recent** (**In Progress** / **Queued** / **Recently Completed** merged with recent reports and historical runs, with per-task exclusivity badges; includes the selected machine's **Interrupted Best Config Batches**, and on **This Machine** clickable **Config Batch** badges) and local **Run History** tabs (search/status filterable table with clickable **Config Batch** attribution badges + right-hand **Run Details** drawer for one-click report viewing/creation, batch navigation, rerun with same config, and batch resume), unified **New Benchmark** launcher for standard task sets and **Long-Context Speed** (`zh-context-speed`: 64K / 128K / 256K, with local offline caching for remote speed results), plus **Best Config** on this machine or a paired remote machine (**Pick Combo** runs up to 24 engine × model pairs at default settings, promotes the top K (default 3) into a per-engine-family parameter round of up to 24 more runs, and shows a recommendation card — highest `zh-core` pass rate among runs at or above the speed floor (decode speed when every run in the batch reports it, otherwise output throughput), ties within 2 questions go to the faster run, or the 3 closest runs when none qualifies; **Tune Parameters** runs a single-engine single-model grid up to 24 combinations for `llama.cpp` and `vLLM` with base preset/tuning profile fill; both preview incompatible, invalid-combo and memory exclusions, run serially with failure isolation and interrupt/continue recovery, pause when a remote machine drops and continue once it reconnects, flag results as **Hardware Changed · May Be Stale** when the machine's GPU, VRAM, memory or engine version differs from the batch snapshot, and offer expandable launch commands and one-click **Save as Preset**), **Thinking Mode** (`Off` / `On`) control across all benchmark engines, live benchmark progress, and **Resource Curves** |
| **Services** *(default)* | Unified local and remote parallel multi-service management with top 3-tile KPI summary strip, an engine-first **Start Model Service** parameter drawer (compatible model filtering with Library guidance, multiple named per-machine/model/engine launch presets plus one-click default reset, **Balanced** / **Low Memory · Long Context** / **High Throughput** tuning profiles, engine-specific tuning controls for `llama.cpp` / `vLLM` / `mlx-lm`, dual-segment weights + KV cache memory budget estimation that blocks over-allocation, fixed/auto port, opt-in **Allow LAN access (`0.0.0.0`)** toggle with security notice, and launch command preview with `extra_args` conflict detection), collapsible managed service cards with a 3-column metric strip and labeled action bar (live measured service process memory + VRAM vs. estimated memory, inline best benchmark throughput & report link, **Adopted** and **LAN Exposed** badges, pre-benchmark external connection detection dialog with dedicated-instance memory check, one-click endpoint copy, **Usage Examples** drawer with `curl`/`Python`/`Environment` snippets & live `/chat/completions` connectivity probe, Web UI & per-service logs access, independent confirmed stop), remote service cards with one-click **Map to a local port** (`127.0.0.1:1800x/v1`) toggles synced with the sidebar active port-mappings popover and system tray menu, multi-notice red **Service Exited Unexpectedly** alert cards (with recent log, OOM hint, and per-card restart/adjust/dismiss; remote crashes never auto-restart), sidebar multi-service quick popover, close-to-tray behavior when **Minimize to tray when closing window** is enabled in Settings (with an adaptive monochrome `IY` tray icon, transparent knockout status dot, hover tooltip, and quick-control menu for services, benchmark queue, downloads, and local port mappings), and discovery of other local OpenAI-compatible services |
| **Library** | Compact inline download progress rows (with per-task stage, speed, ETA, and cancellation), bottom-left sidebar **Hardware & Readiness** popover (`device-check`, naming a missing engine or model with a shortcut to the matching tab), and unified **Recommended** / **Models** / **Engines** tabs for both **This Machine** and paired remote machines: slot-aligned **Model Cards** with real-time search & pagination, parameter/quantization/architecture/context/recommended-RAM specs, benchmark evidence badges, direct Hugging Face / ModelScope homepage links (with brand logos; local assets recover custom-URL homepages across restarts via `source.json`, while remote assets resolve from the machine's completed download history or built-in catalog matching), bottom-right folder hover popover (absolute path copy + local folder reveal), hardware-aware starter recommendations (`mlx-lm`, `vllm-metal`, `llama.cpp`, `NInfer`, `PolyStrata`), platform-filtered engine catalogs (for remote Windows/Linux/macOS machines), remote direct-on-machine downloads (Hugging Face, ModelScope, and custom repo/URL downloads pulled directly by the remote agent with streaming progress and cancellation), remote VRAM fit badges, managed remote asset deletion, remote custom model directory management, per-machine download directory (**View Machine Specs** drawer) for engines and models, per-machine isolated benchmark evidence syncing, upstream engine version update checks with one-click updates across local and remote machines (managed Python venv in-place upgrades and managed binary replacement), one-click **Standalone Model Serving**, local engine setup wizard, and unified **Managed** vs. **Linked** engine management |
| **Reports** | Unified **Benchmark Reports**, **Long-Context Speed**, and **Best Config** tabs: searchable and source-filterable (`All` / `Standard` / `Config Batch`) list of local and automatically synced remote v3 `studio.json` reports (completed remote runs automatically export and sync `studio.json` under `<workspace>/remote_reports/<node_id>/<remote_report_id>/` with provenance flags, run exclusivity, inline engine/speed/memory summaries, **Config Batch** badges, direct **View Best Config Batch** buttons on cards and report headers, and source-machine `Resume`/`Rerun` routing disabled when offline), multi-run **Batch Overview** table (sortable by pass rate or speed with one-click row switching) and searchable **Select Run** switcher (with model, engine, context length, pass rate, and speed summary), dedicated **Best Config** batch overview cards with recommended winner strips, side-by-side **Cross-Machine Report Comparison** (quality pass rate, median/P95 request latency (`p50`/`p95`), decode speed and output throughput with speedup ratio, peak memory preserving `null` as `—`, and aligned per-case outputs), one-click **Export Benchmark Image** (native 2× Retina PNG copy/save across four chart styles—multi-panel vertical bars, Pareto quality-vs-speed frontier, single-model sheet, and ranked horizontal bars—following the active Studio accent theme with landscape/portrait layouts, light/dark toggle, and hardware privacy redaction), exclusivity badges (**Exclusive** / **External connections**), sandboxed animated SVG showcase (with source view), quality/latency/decode-and-output-throughput/resource breakdowns, searchable and quality-filterable (`All` / `Pass` / `Fail`) **Per-Case Results**, **Long-Context Speed** results, and report creation from selected run history |
| **Settings** *(sidebar footer)* | **General** tab (**Appearance** `Light` / `Dark` / `Follow System` with live visual previews, **Accent Color** picker with 5 themes—`Slate Cobalt` default, `Obsidian Indigo`, `Graphite Teal`, `Warm Paper`, `Refined Mono`—and **Font Size** selector `Smaller` / `Small` / `Default` / `Large` / `Larger`, **Language** `Follow System` / `English` / `简体中文`, **System Tray** & **Keep local services running when closing Studio** toggle, **Workspace Directory** single unified root for `results/`, `models/`, `engines/`, `reports/`, and `remote_reports/` with separate actions for **Clean Current Machine Artifacts** and **Clean Cached Remote Reports**, **Default Download Source** `ModelScope` *(default)* / `Hugging Face`, **Network & Proxy** scoped HTTP(S) download proxy, and **Software Update** automatic GitHub Releases check & one-click SHA-256 verified self-update) and **About** tab (app version, CLI version, build time, Git commit ID, and copy action) |

## Internationalization (i18n)

Studio ships with full **English** (`en`) and **Simplified Chinese** (`zh-Hans`) catalogs powered by `mygo/i18n` and embedded JSON resources in `studio/internal/l10n`:

- **Live switching:** Open **Settings → Language** and choose **Follow System**, **English**, or **简体中文**. Labels, navigation, notifications, and tray items update immediately without restarting Studio.
- **Environment override:** Set `MYGO_LOCALE=en` or `MYGO_LOCALE=zh-Hans` when launching Studio to override the resolved locale.
- **UI debug language preview:** `--debug-ui` mode supports switching languages live alongside scenario presets.
- **macOS bundle localization:** Packaged `.app` bundles include `en.lproj` and `zh-Hans.lproj` (`CFBundleLocalizations`) so macOS system menus and dialogs follow the selected locale.

## Build and run

For paired checkout development (builds both CLI and Studio into an isolated `.inferyard-dev/` profile), run from the repository root (see [tools/README.md](../tools/README.md)):

```sh
mise run dev
```

To build Studio directly from `studio/`:

```sh
mise exec -- env GOTOOLCHAIN=go1.27.3 GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0 go build -o build/inferyard-studio .
./build/inferyard-studio
```

To cross-build unsigned distributions (`darwin-arm64`, `windows-amd64`, `linux-amd64`) into `dist/`:

```sh
mise exec -- env GOTOOLCHAIN=go1.27.3 GOPROXY=https://goproxy.cn,direct sh scripts/build-all.sh
```

Formal release artifacts (`.dmg`, Inno Setup `.exe`, `.tar.gz`) are built natively with `-tags release` by [release.yml](../.github/workflows/release.yml). App version metadata lives in [mygo.config.ts](mygo.config.ts). Settings are stored under `InferYard Studio/settings.json` in the OS user configuration directory.

## UI debug preview

Open simulated native pages without touching `core.Service`, user settings, or model processes (available only in `ui_debug && !release` builds; formal release builds reject `--debug-ui`):

```sh
mise exec -- go run -tags ui_debug . --debug-ui
```

Use the sidebar scenario selector to jump to a starting state (including **Design System · Color Audit**, ten **Best Config** scenes covering parameter-grid configuration, running, partial failure, and completed results, pick-combo configuration, round 1, round 2, recommended, and no-qualified results, and a remote batch paused by a machine disconnect with changed hardware, and seven in-memory multi-machine scenarios covering zero-IP pairing, first-time & cross-subnet pairing, pairing confirmation, remote services with active port mappings, remote library recommendations/downloads, machine specs & offline snapshots, and side-by-side report comparison—sharing the production UI with zero network listeners or disk writes), switch accent color themes and UI languages live, or drive workflows end-to-end through normal page controls.

To tune entrance motion live, start the debug build with `INFERYARD_MOTION_TUNER=1`. A **Motion** button appears in the bottom-right corner; its panel adjusts each motion family (menus, side panels, dialogs, previews, tooltips, sections, lists, toasts, pages, drawers) with sliders, replays at 1x or 0.25x, and **Copy Tokens** copies the values in the format of `internal/pages/motion_tokens.go`:

```sh
INFERYARD_MOTION_TUNER=1 mise exec -- go run -tags ui_debug . --debug-ui
```

## Verification

Preferred root-level `mise` tasks (run from the repository root):

```sh
mise run check:fast                  # Fast PR gate: CLI/Studio lint, compile, schemas, 500-line cap
mise run lint:studio                 # Studio Go vet (default + ui_debug) and i18n/release gates
mise run test:studio                 # Studio Go unit tests (macOS)
mise run test:studio:preview         # UI debug preview Go tests (macOS)
mise run test:studio:e2e             # Boundary E2E with synced CLI (cross-platform)
mise run test:studio:e2e:polystrata  # Real-machine PolyStrata lifecycle E2E (opt-in, uses local assets)
mise run test:studio:e2e:bonsai      # Real-machine Bonsai 2.5 27B lifecycle E2E (opt-in, uses local assets)
mise run test:studio-ui              # macOS native UI E2E: daily 8 workflows
mise run test:studio-ui:full         # macOS native UI E2E: all 17 workflows
mise run test:studio-ui:polystrata   # Local-only real-window PolyStrata UI E2E (not run in CI)
mise run test:studio-ui:bonsai       # Local-only real-window Bonsai 2.5 27B UI E2E (not run in CI)
mise run test:studio-ui:engines      # Local real-window 4-engine one-click upgrade & run UI E2E
mise run test:studio-ui:engines:ci   # Lightweight 3-engine real-window UI E2E (run in Nightly CI)
```

Additional direct checks from `studio/`:

```sh
mise exec -- env GOTOOLCHAIN=go1.27.3 GOPROXY=https://goproxy.cn,direct CGO_ENABLED=0 go test -tags ui_debug,release . -count=1
mise exec -- python -m unittest discover -s scripts -p 'test_*.py'
mise exec -- python -m unittest discover -s tests/ui -p 'test_*.py'
```

- Boundary E2E (`tests/e2e`) runs the real CLI against a fake engine; see [tests/e2e/README.md](tests/e2e/README.md).
- macOS native window E2E drives XCUITest against `--debug-ui`; see [tests/ui/README.md](tests/ui/README.md).
- Brand marks in `internal/pages/brand_icons` identify upstream engines and model families from [`ggml-org/llama-brand`](https://github.com/ggml-org/llama-brand), [`simplexai-labs/PolyStrata`](https://github.com/simplexai-labs/PolyStrata), [`Niko1221/Strata`](https://github.com/Niko1221/Strata), [`ml-explore/mlx`](https://github.com/ml-explore/mlx), and [`lobehub/lobe-icons`](https://github.com/lobehub/lobe-icons); all trademarks belong to their respective owners.

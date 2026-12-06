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

1. On first launch (**Inference → Overview**), choose **Prepare Environment** to set up or reuse `uv` (`>= 0.13.6`), `inferyard`, and the unified workspace directory (`~/.inferyard/workspace`, storing `results/`, `models/`, `engines/`, and `reports/`). After upgrading Studio, an outdated CLI is upgraded automatically in the background, and an error banner is shown only if the CLI upgrade fails.
2. Right on **Overview**, inspect your hardware summary and benchmark-backed hardware-aware starter recommendations (with measured `zh-core` scores and decode speed / output throughput across native `mlx-lm` & `vllm-metal` on Apple Silicon, `llama.cpp` & `NInfer` on CUDA / CPU+GPU hybrid machines, and `PolyStrata`). Click **Download** to install a recommended combo, or click **Run Now** / **Configure…** directly once installed. For full asset management, open the dedicated **Models** (GGUF, directory, `.ninfer`, and `PolyStrata Pack`) or **Engines** (one-click standalone installs, updates, hardware-recommended badges, official Strata installers, and local engine registration) pages.
3. On **Services**, manage parallel local and remote model services with live memory telemetry, Web UI links, OpenAI API endpoints, **Usage Examples** (`curl`/`Python`/`Environment` + live probe), and saved presets. Whenever you want to benchmark or compare results, switch the sidebar top workspace toggle from **Inference** to **Benchmark** (background services stay running untouched; clicking **Benchmark** on a service card or **Run with Config** on a Best Config winner / report seamlessly bridges the two workspaces).
4. Live service, benchmark queue, download, hardware readiness, local port-mapping status, notifications, and **Settings** stay docked in the sidebar footer across both workspaces, while subpage back navigation sits in the left sidebar header:

| View | What it provides |
| --- | --- |
| **Machine Switcher & Workspace Toggle** *(sidebar top)* | Switch **This Machine** and paired remote machines (probe online status & latency, inspect **View Machine Specs**, upgrade outdated remote CLI, or `+` **Add Remote Machine** via zero-IP `inferyard join <code>` or first-time/cross-subnet bootstrap commands), then toggle between **Inference** (**Overview / Services / Models / Engines**) and **Benchmark** (**Benchmarks / Reports**) with live cross-workspace activity dots and zero interruption to running workloads |
| **Overview** *(Inference · default)* | Hardware & readiness summary (or active live service highlight strip with quick **Web UI**, **Usage Examples**, and **Manage Services** shortcuts when running), inline download progress, benchmark-backed hardware-aware model + engine recommendations with one-click download and direct **Run Now** / **Configure…** launch once installed, plus quick **Recently Launched** presets |
| **Services** *(Inference)* | Unified local and remote parallel multi-service management with top 3-tile KPI summary strip, an engine-first **Start Model Service** parameter drawer (compatible model filtering, named per-machine/model/engine launch presets, **Balanced** / **Low Memory · Long Context** / **High Throughput** tuning profiles, engine-specific tuning controls for `llama.cpp` / `vLLM` / `mlx-lm`, dual-segment weights + KV cache memory budget estimation, fixed/auto port, opt-in **Allow LAN access (`0.0.0.0`)** toggle, and launch command preview), collapsible managed service cards with 3-column metrics and labeled actions (endpoint copy, **Usage Examples** drawer with live probe, Web UI, logs, **Benchmark** bridge, confirmed stop), remote **Map to a local port** (`127.0.0.1:1800x/v1`) toggles, unexpected-exit recovery alerts, system tray integration, and discovery of other local OpenAI-compatible services |
| **Models** *(Inference)* | Dedicated local and remote model management: inline download progress, storage summary and extra model directories, searchable paginated installed **Model Cards** with one-click local serving, benchmark shortcut, homepage links, folder reveal, and safe uninstall, plus searchable **Downloadable Models** catalog (`ModelScope` / `Hugging Face`), hardware fit badges, and custom URL resolution (`model resolve`) |
| **Engines** *(Inference)* | Dedicated local and remote engine management: installed **Managed** vs. **Linked** engines with compute backend badges, version/update detection and one-click upgrades, collapsible local engine registration wizard, plus platform-filtered **Downloadable Engines** catalog highlighting hardware-recommended engines (`mlx-lm`, `vllm-metal`, `llama.cpp`, `NInfer`, `PolyStrata`, official `Strata`, and external `LM Studio`) |
| **Benchmarks** (`+`) *(Benchmark)* | Unified local and remote **Active & Recent** (**In Progress** / **Queued** / **Recently Completed** merged with recent reports and interrupted **Best Config** batches) and **Run History** tabs, unified **New Benchmark** launcher for standard task sets (`zh-core` + `zh-svg-pelican`), **Long-Context Speed** (`64K / 128K / 256K`), and **Best Config** (**Pick Combo** & **Tune Parameters** with **Save as Preset** and **Run with Config** bridge back to Inference), **Thinking Mode** (`Off` / `On`), live progress, and **Resource Curves** |
| **Reports** *(Benchmark)* | Unified **Benchmark Reports**, **Long-Context Speed**, and **Best Config** tabs: local and auto-synced remote v3 `studio.json` reports, multi-run **Batch Overview**, **Cross-Machine Report Comparison**, 2× Retina PNG **Export Benchmark Image**, sandboxed animated SVG showcase, searchable **Per-Case Results**, and **Run with Config** bridge back to **Services** |
| **Settings** *(sidebar footer)* | **General** tab (**Appearance** `Light` / `Dark` / `Follow System`, 5 accent themes, 5 font size presets, **Language** `Follow System` / `English` / `简体中文`, **System Tray** & **Keep local services running when closing Studio**, unified **Workspace Directory** and artifact cleanup, **Default Download Source**, scoped HTTP(S) proxy, and **Software Update**) and **About** tab (app/CLI versions, build info, diagnostics copy) |

## Local MCP server

When InferYard Studio runs normally (not in `--debug-ui` preview mode), it hosts a local Model Context Protocol (MCP) server bound strictly to `127.0.0.1` on an ephemeral port and writes a `0600` discovery file `mcp-endpoint.json` beside `settings.json` (containing the loopback URL and a random per-launch Bearer token). Requests require the matching `Authorization: Bearer <token>` header, reject non-loopback `Host` headers, and reject any browser `Origin` header.

Two connection modes share the same running `core.Service` instance so changes stay live in the Studio UI, paired remote nodes remain connected, and long-running tasks outlive MCP client sessions:

- **Stdio bridge (recommended for desktop agents):** Run the same Studio binary with the `mcp` subcommand:

  ```sh
  # macOS (installed .app)
  /Applications/InferYard\ Studio.app/Contents/MacOS/inferyard-studio mcp

  # Local build or custom discovery file
  ./build/inferyard-studio mcp --endpoint-file /path/to/mcp-endpoint.json
  ```

  The bridge reads `mcp-endpoint.json` (or `INFERYARD_STUDIO_MCP_ENDPOINT`), reconnects automatically if Studio restarts, and keeps `initialize`/`ping`/`tools/list` responsive with an explicit `studio_not_running` error on tool calls when Studio is closed.

- **Local Streamable HTTP:** Read `url` and `token` from `mcp-endpoint.json` and send JSON-RPC 2.0 `POST` requests to `/mcp` with `Authorization: Bearer <token>`.

Exposed tool groups cover Studio status/settings/events, local and remote assets/engines/downloads, model services/logs/presets, standard/long-context/Best Config sweeps, reports and comparisons, and remote node pairing/SSH/tunnels. Destructive tools (`asset_delete`, `workspace_cleanup`, `node_remove`, `services_stop_all`) require explicit `confirm: true`, and credentials are referenced only by environment variable name (`token_env` / `password_env`).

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

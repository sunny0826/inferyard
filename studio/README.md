<p align="left">
  <img src="resources/icon.png" alt="InferYard Studio icon" width="76" height="76">
</p>

# InferYard Studio

InferYard Studio is a native Go (`1.27.3`) desktop app built on [onevra](https://github.com/oneo-me/onevra) UI components and MyGo `v0.11.1`, with bundled **Geist** typography and **Kubai Icons** (Line style) icons (see [DESIGN.md](../DESIGN.md)). Pages call `core.Service` in-process and invoke the [CLI subproject](../cli/README.md) (`inferyard`) for benchmark execution and `studio.json` report generation.

## Pages and first launch

On macOS, open the downloaded `.dmg` from [Releases](https://github.com/sunny0826/inferyard/releases/latest), drag `InferYard Studio.app` into `Applications`, and clear the quarantine attribute before first launch (the release build is unsigned):

```sh
xattr -dr com.apple.quarantine /Applications/InferYard\ Studio.app
```

1. On launch, Studio automatically prepares the local runtime environment in a non-blocking top strip (creating `~/.inferyard/workspace/{results,models,engines,reports}`, installing or upgrading `uv >= 0.13.6` and the matching `inferyard` CLI, initializing the workspace, and scanning local hardware). You can cancel, retry, or adjust the workspace path, download source (`ModelScope` / `Hugging Face`), and proxy inline without leaving the current page—and paired remote machines stay usable while local setup runs.
2. Right on **Overview**, inspect your hardware summary and benchmark-backed hardware-aware starter recommendations (with measured `zh-core` scores and decode speed / output throughput across native `mlx-lm` & `vllm-metal` on Apple Silicon, `llama.cpp` & `NInfer` on CUDA / CPU+GPU hybrid machines, and `PolyStrata`). Click **Download** to install a recommended combo, or click **Run Now** / **Configure…** directly once installed. For full asset management, open the dedicated **Models** (GGUF, directory, `.ninfer`, and `PolyStrata Pack`) or **Engines** (one-click standalone installs, updates, hardware-recommended badges, official Strata installers, and local engine registration) pages.
3. On **Services**, manage parallel local and remote model services with live memory telemetry, Web UI links, OpenAI API endpoints, **Usage Examples** (`curl`/`Python`/`Environment` + live probe), and saved presets. Whenever you want to benchmark or compare results, switch the sidebar top workspace toggle from **Inference** to **Benchmark** (background services stay running untouched; clicking **Benchmark** on a service card or **Run with Config** on a Best Config winner / report seamlessly bridges the two workspaces).
4. Live service, benchmark queue, download, hardware readiness, local port-mapping status, notifications, and **Settings** stay docked in the sidebar footer across both workspaces, while subpage back navigation sits in the left sidebar header:

| View | What it provides |
| --- | --- |
| **Machine Switcher & Workspace Toggle** *(sidebar top)* | Switch **This Machine** and paired remote machines (probe online status & latency, inspect **View Machine Specs**, upgrade outdated remote CLI, or `+` **Add Remote Machine** via zero-IP `inferyard join <code>` or first-time/cross-subnet bootstrap commands), then toggle between **Inference** (**Overview / Chat / Services / Models / Engines**) and **Benchmark** (**Benchmarks / Reports**) with live cross-workspace activity dots and zero interruption to running workloads |
| **Overview** *(Inference · default)* | Hardware & readiness summary (or interactive live service action cards with endpoint copy, live metrics, **Web UI**, **Usage Examples**, **Params**, logs, **Benchmark**, remote tunnels, confirmed **Stop**, and **Manage Services** shortcut when running), inline download progress, unified hardware-aware Model Catalog Spotlight recommendations with 5-tier fit badges, one-click download, and direct **Run Now** / **Configure…** launch once installed, plus **Recently Launched** presets |
| **Chat** *(Inference · auto-shown when model services are running)* | Pure-Go native multi-turn model chat over local managed services, discovered external OpenAI-compatible endpoints, and remote machine services (with inline one-click **Open Local Port Mapping**). Includes a unified 48px header (model switcher, context usage pill, **History** / **Parameters** drawers, and **New Chat**), streaming SSE replies with engine-aware **Thinking Mode** toggle (`Switch`) and collapsible thinking trace, GFM Markdown tables, syntax-highlighted code blocks, inline message editing/regeneration, live `TTFT` / `Decode` (or `Output Throughput` fallback) telemetry, and local session persistence (`chat-sessions.json`) |
| **Services** *(Inference)* | Unified local and remote parallel multi-service management with top 3-tile KPI summary strip, an engine-first **Start Model Service** parameter drawer (compatible model filtering, named per-machine/model/engine launch presets, **Balanced** / **Low Memory · Long Context** / **High Throughput** tuning profiles, engine-specific tuning controls for `llama.cpp` / `vLLM` / `mlx-lm`, dual-segment weights + KV cache memory budget estimation, fixed/auto port, opt-in **Allow LAN access (`0.0.0.0`)** toggle, and launch command preview), collapsible managed service cards with 3-column metrics and labeled actions (endpoint copy, **Usage Examples** drawer with live probe, Web UI, logs, **Benchmark** bridge, confirmed stop), remote **Map to a local port** (`127.0.0.1:1800x/v1`) toggles, unexpected-exit recovery alerts, system tray integration, and discovery of other local OpenAI-compatible services |
| **Models** *(Inference)* | Dedicated local and remote model management: inline download progress, storage summary and extra model directories, searchable paginated installed **Model Cards** with one-click local serving, benchmark shortcut, homepage links, folder reveal, and safe uninstall, plus the unified searchable **Downloadable Models** catalog (`ModelScope` / `Hugging Face`) with **Verified (L2)** / **Pending (L1)** curation tiers, intent/engine filters, 5-tier hardware fit badges, family variant drawer, and custom URL resolution (`model resolve`) |
| **Engines** *(Inference)* | Dedicated local and remote engine management: installed **Managed** vs. **Linked** engines with compute backend badges, version/update detection and one-click upgrades, collapsible local engine registration wizard, plus platform-filtered **Downloadable Engines** catalog highlighting hardware-recommended engines (`mlx-lm`, `vllm-metal`, `llama.cpp`, `NInfer`, `PolyStrata`, official `Strata`, and external `LM Studio`) |
| **Benchmarks** (`+`) *(Benchmark)* | Unified local and remote **Active & Recent** (**In Progress** / **Queued** / **Recently Completed** merged with recent reports and interrupted **Best Config** batches) and **Run History** tabs, unified **New Benchmark** launcher for standard task sets (`zh-core` by default, optional `zh-svg-pelican`), **Long-Context Speed** (`64K / 128K / 256K`), and **Best Config** (**Pick Combo** & **Tune Parameters** with **Save as Preset** and **Run with Config** bridge back to Inference), **Thinking Mode** (`Off` / `On`), live progress, and **Resource Curves** |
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

Exposed tool groups cover Studio status/settings/events, local and remote assets/engines/downloads, model services/logs/presets, standard/long-context/Best Config sweeps, reports and comparisons, and remote node pairing/tunnels. Destructive tools (`asset_delete`, `workspace_cleanup`, `node_remove`, `services_stop_all`) require explicit `confirm: true`, and credentials are referenced only by environment variable name (`token_env`).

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
mise exec -- go build -o build/inferyard-studio .
./build/inferyard-studio
```

To cross-build unsigned distributions (`darwin-arm64`, `windows-amd64`, `linux-amd64`) into `dist/`:

```sh
mise exec -- sh scripts/build-all.sh
```

Formal release artifacts (`.dmg`, Inno Setup `.exe`, `.tar.gz`) are built natively with `-tags release` by [release.yml](../.github/workflows/release.yml). App version metadata lives in [mygo.config.ts](mygo.config.ts). Settings are stored under `InferYard Studio/settings.json` in the OS user configuration directory.

## UI debug preview

Open simulated native pages without touching `core.Service`, user settings, or model processes (available only in `ui_debug && !release` builds; formal release builds reject `--debug-ui`):

```sh
mise exec -- go run -tags ui_debug . --debug-ui
```

Use the sidebar scenario selector to jump to a starting state (including **Design System · Color Audit**, **Models · Cards**, **Models · Edge States**, **Best Config** scenes covering parameter-grid configuration, pick-combo configuration, and recommended results, and seven in-memory multi-machine scenarios covering zero-IP pairing, first-time & cross-subnet pairing, pairing confirmation, remote services with active port mappings, **Remote · Models & Engines** recommendations/downloads, machine specs & offline snapshots, and side-by-side report comparison—sharing the production UI with zero network listeners or disk writes), switch accent color themes and UI languages live, or drive workflows end-to-end through normal page controls.

## Verification

Preferred root-level `mise` tasks (run from the repository root):

```sh
mise run check:fast                  # Fast PR gate: CLI/Studio lint, compile, schemas, 500-line cap
mise run lint:studio                 # Studio Go vet (default + ui_debug) and i18n/release gates
mise run test:studio:all             # Recommended: Studio Go unit + ui_debug preview in one pass
mise run test:studio:race            # Studio Go race-detector unit tests (core/design/mcp/remote/evidence/inferyard/desktop)
mise run test:studio                 # Studio Go unit tests across all packages
mise run test:studio:preview         # UI debug preview Go tests
mise run test:studio:e2e             # Boundary E2E with synced CLI (cross-platform)
mise run test:tools                  # Repo tools, studio/scripts, and studio/tests/ui Python unittests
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
mise exec -- go test -tags ui_debug,release . -count=1
mise exec -- python -m unittest discover -s scripts -p 'test_*.py'
mise exec -- python -m unittest discover -s tests/ui -p 'test_*.py'
```

- Boundary E2E (`tests/e2e`) runs the real CLI against a fake engine; see [tests/e2e/README.md](tests/e2e/README.md).
- macOS native window E2E drives XCUITest against `--debug-ui`; see [tests/ui/README.md](tests/ui/README.md).
- Brand marks in `internal/pages/brand_icons` identify upstream engines and model families from [`ggml-org/llama-brand`](https://github.com/ggml-org/llama-brand), [`simplexai-labs/PolyStrata`](https://github.com/simplexai-labs/PolyStrata), [`Niko1221/Strata`](https://github.com/Niko1221/Strata), [`ml-explore/mlx`](https://github.com/ml-explore/mlx), and [`lobehub/lobe-icons`](https://github.com/lobehub/lobe-icons); all trademarks belong to their respective owners.

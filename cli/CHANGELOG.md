# Changelog

## 0.0.34

- feat(studio): redesign tactile buttons and card layouts across Studio (#368)
- style(studio): refine content header typography and toolbar button grammar (#367)
- feat(cli): unify managed engine receipts, prepare-venv command, and assets scan discovery (#366)
- feat(studio): decouple PolyStrata engine install/upgrade from model downloads (#365)
- feat(cli): decouple PolyStrata engine-only setup and Strata Pack model acquisition (#364)
- fix(studio): eliminate layout shifts across shared primitives and screens (#363)
- fix(cli,studio): restore PolyStrata upgrade imports and surface CLI/output conflict diagnostics (#361)
- feat(studio): redesign services recent launches list with compact layout and preset management (#362)
- feat(studio): support both Hugging Face and ModelScope links on model cards (#360)
- fix(studio): expose LAN endpoint label in AX and restore PolyStrata dropdown option
- test(studio): align native XCUITest selectors with starter and AX button contracts
- fix(cli,studio): preserve non-Darwin installation auto offload and Metal mlx-lm UI run
- fix(cli,studio): address review findings on installation serve plan and card-scoped checks
- fix(cli,studio): fall back to CPU on no-Metal macOS VMs and align UI model card checks

## 0.0.33

- feat(studio,cli): polish multi-run batch report UI and complete preview E2E coverage (#356)
- feat(studio): polish best config launcher and result page layout (#357)
- feat(studio): polish reports page styling and add direct Best Config batch actions (#355)
- fix(errors): unify CLI-Studio error contracts, bilingual catalogs, and recovery UI (#354)
- feat: integrate cross-platform benchmark data and NInfer into starter recommendations (#353)

## 0.0.32

- feat(studio): redesign model library as cards with homepage links and Remix Icons (#351)
- docs(report): add Linux 2GB VRAM + 39GB RAM benchmark report
- chore(i18n,docs,report): unify bilingual terminology glossary across repo
- docs(report): add unified glossary and standardize report terminology
- docs(report): replace colloquial jargon and insider abbreviations with plain language
- docs(report): add NInfer MTP4 and 32K/64K long-context results to Windows report
- docs(report): add macOS M5 Pro 64GB unified memory benchmark report
- docs(report): add KVMem tiered KV cache and 64K long-context benchmarks
- feat(cli): add unattended matrix run and inferyard mcp for multi-node benchmarks (#350)
- fix(studio,cli): clarify user-facing copy, distribution labels, and add Windows benchmark report (#348)

## 0.0.31

- feat(studio): rank Config Sweep by decode speed when every run reports it (#346)
- feat(cli,studio): record llama.cpp decode speed for local runs and report it to Studio (#344)
- test(studio): install mock beforeCall once before service start to avoid data race
- test(studio): harden deterministic gates for reconnect, list fetch, and shutdown
- fix(studio): coordinate reconnect sync with download completion gating
- fix(studio): require applied asset scan seq and batch reconnect done sync
- fix(studio): gate done state across cancel RPC and download list syncs
- fix(studio): refresh remote node assets before marking download done
- fix(cli): resolve Windows PolyStrata tokenizer, CUDA DLLs, and service reuse CWD (#343)
- test(mlx): verify cross-thread GenerationQueue execution and legacy stream fallback (#342)
- fix(cli,studio): stop one crashed sweep item from failing the rest of the batch (#341)
- fix(studio): polish benchmarks list sweep folding, remote titles, and live state (#340)
- feat(studio): refine entrance motion across overlays, layers, and layout changes (#339)

## 0.0.30

- fix(cli,studio): use the GPU for remote llama.cpp services and budget sweeps against host RAM (#337)
- fix(cli): support standalone chat_template.jinja and multimodal processor configs in directory models (#336)
- fix(studio): pin ModelScope catalog mirror URLs to commit revisions (#335)
- fix(cli,studio): harden directory model resume and bundle Linux CUDA 12.8 runtime (#334)

## 0.0.29

- fix(cli,studio): hide uncollected resource panels and clean up missing-metric noise (#332)
- feat(cli,studio): configurable per-node download directory for remote engines and models (#331)
- feat: add explicit CPU and GPU compute badges across engines, benchmarks, reports, and CLI (#330)
- feat(cli): continue llama.cpp runs after interrupted drain without service restart (#329)
- feat(cli,studio): add per-process NVIDIA GPU memory to resource curves (#328)
- feat(studio): unify remote node upgrade button as icon button (#327)
- fix(studio): fix missing l10n keys for remote benchmark and add key check (#326)

## 0.0.28

- feat(cli,studio): report launch command and run exclusivity from remote nodes (#324)
- feat(studio): run Best Config on paired remote nodes (Config Sweep slice 3) (#322)
- feat(download): accelerate asset transfers with parallel HTTP Range and Windows system proxy fallback (#323)
- style(studio): move page titles and action buttons into shell header (#321)
- ci(nightly): consolidate macos-15 suites onto single runner to prevent queue starvation (#320)
- feat(studio): add Best Config pick-combo round and recommendation (Config Sweep slice 2) (#319)
- feat(studio): add local Best Config (Config Sweep) parameter grid benchmarking (#318)
- fix(cli,studio): prefer CUDA engine builds on NVIDIA hosts and clarify memory safety stops (#317)
- feat(cli,studio): enable Linux x64 remote engine installs, missing-asset badges, and one-click node CLI upgrade (#316)

## 0.0.27

- feat(studio): engine-first service parameter drawer with tuning profiles and command preview (#314)
- feat(studio): redesign system tray icon and quick-control UX (#313)
- refactor(cli,studio): unify thinking configuration to on/off toggle (#312)
- perf: eliminate model weight hashing and batch benchmark setup into a single CLI call (#311)
- style(studio): polish UI micro-details, focus geometry, and copy (#310)
- style(studio): remove extra top spacing above content and drawer titles (#309)

## 0.0.26

- feat(studio,node): unify local and remote UX across library, services, benchmarks, and reports (#306)
- fix(studio,cli): await node sync on shutdown and isolate local vllm startup (#307)
- docs(skills): add multi-platform real-machine E2E playbook for macOS, Windows, and Linux (#305)
- fix(cli,node): unblock remote Windows llama-cpp E2E flow and TUN-safe LAN discovery (#304)
- feat(studio,node): unify target machine management and remote model library (#303)
- chore(test): prune implementation-only tests and redundant lint steps (#302)
- test(studio,cli): add real-machine LAN broadcast & 5-min pairing expiry E2E tests and fix Windows UDP discovery (#301)
- feat(studio): unify status, notifications, and settings into sidebar footer icon bar (#300)

## 0.0.25

- fix(studio,ci): fix nightly macOS UI E2E regressions and switch nightly to manual dispatch (#298)
- feat(studio,cli): add zero-IP LAN pairing and streamline remote onboarding (#297)
- fix(studio,cli): fix Windows node join scripts, verification fallback, and autostart flags (#296)
- style(studio): polish UI design system, multi-node views, tables, and dialogs (#295)
- fix(studio): sync CLI readiness immediately on upgrade completion (#294)
- feat: add configurable thinking mode and display across benchmark engines (#293)

## 0.0.24

- feat(studio,cli): add multi-node remote benchmarking, one-line join pairing, and mTLS tunnels (#291)
- fix(cli): honor bundle max_tokens hints in community candidate configs (#290)
- feat(studio): merge live run details into running benchmark task page (#289)
- fix(studio): unblock binary engine benchmarks when local engine skips device_check (#288)

## 0.0.23

- feat(cli,studio): upgrade PrismML llama.cpp to b12232 and onboard Bonsai 2.5 27B (#286)
- fix(studio): require engine selection before choosing benchmark model (#285)
- refactor: remove SGLang engine support until macOS upstream matures (#284)
- fix(studio): hide ready task guide banner on library page (#283)
- docs(release): document auto-fix and tag reuse on unpublished release CI failure (#282)

## 0.0.22

- style(studio): standardize page button placement and adopt icon-only tool actions (#279)
- feat(studio): merge local engine settings into library (#278)
- feat(studio): add Geist/Reicon UI design system, font size presets, and unified left-sidebar back nav (#277)
- fix(studio): clean up replaced managed PolyStrata on upgrade and allow deleting old installs (#276)
- fix(studio,ci): resolve Nightly macOS UI E2E regressions and move cron off-peak (#275)
- feat(studio): show expected answer for failed cases in detail modal (#274)
- refactor: decouple benchmark bundles into root benchmarks/ directory (#273)

## 0.0.21

- feat(studio): add multi-engine real UI upgrade & run E2E and fix macOS engine upgrades (#270)
- feat(studio): unify hover-intent timings, toolbar tooltip groups, and overlay motion (#269)
- fix(engine): unify model-engine association, mlx-lm serving, and llama-cpp upgrades (#268)
- feat(studio): add configurable default model download source (#267)
- feat(cli,studio): add Library Recommended tab, mlx-lm recommendations, and polish PolyStrata setup drawer (#266)

## 0.0.20

- feat(cli,studio): add PolyStrata thinking config and fix worker RSS tracking (#264)
- feat(cli,studio): polish run detail and report UI and add case Q&A inspection (#263)
- feat(studio): managed one-click engines, live tray status, and icon buttons (#261)
- feat(studio): unify task steps and live progress with PipelineRail (#262)
- fix(studio): replace wrong engine icons and optimize model brand icons (#260)
- fix(cli,studio): avoid false incompatible artifact banner during active benchmark runs (#258)
- feat(studio): refresh design system palettes, accent picker, optical icon buttons, and tiered notices (#259)
- ci: split fast PR lint/compile gates from heavy Nightly CI (#257)

## 0.0.19

- fix(studio): resolve 12 UI/UX issues identified via native UI E2E and visual audit (#255)
- fix(release,studio): publish PyPI before Studio release and retry auto CLI upgrade (#254)
- fix(studio): anchor update prompt and notification overlays with absolute bounds (#253)

## 0.0.18

- feat(studio): unify design-system sizing and polish Library, Benchmarks, and Run History UX (#251)
- refactor: decouple Studio UI/preview hotspots and share dev assets across worktrees (#250)
- perf(polystrata): speed up Studio service and multi-bundle startup (#249)
- fix(studio): discover versioned PolyStrata installations in local E2E (#248)
- perf(studio): slim UI refresh pipeline and cache CLI/workspace probes (#247)
- feat(studio): add workspace benchmark artifact cleanup action (#246)

## 0.0.17

- perf: eliminate model hashing, pre-run probes/waits, and cold service restarts (#244)
- perf(studio): speed up task detail and report loading (#243)
- refactor: remove remaining anti-tamper locks across power, model hashing, community, and lab paths (#242)
- refactor: remove anti-tamper runtime allowlists while preserving safety floors (#241)
- refactor: remove temperature stop thresholds and retain telemetry recording (#240)
- fix(studio): remove source dropdown from resource temperature chart (#239)
- fix: support PolyStrata v0.2.20-poly.5 layout and one-click updates (#238)

## 0.0.16

- fix(studio): support real PolyStrata lifecycle and add opt-in local E2E suites (#236)
- fix(studio): restore sidebar/library accessibility roles and sync native preview UI tests (#235)
- fix(studio): verify local engines on benchmark and service entry and sync service handoff (#234)
- perf(studio): optimize local model startup latency, concurrency, and error diagnostics (#233)
- feat(studio): automatic engine version checks and one-click updates (#232)
- feat(studio): serve update manifest via Cloudflare R2 (#231)

## 0.0.15

- feat(studio): replace benchmark ETA guesswork with backend elapsed time (#229)
- fix(studio): move notification bell to top-right header and polish popover (#228)
- feat(studio): trailing sidebar toggle and P4 evidence feedback, runtime memory, exclusivity checks, and engine updates (#227)
- perf(cli): eliminate local-engine re-verification overhead on macOS (#226)
- feat(studio): multi-service concurrency, port conflict checks, memory budget, and LAN access (P3) (#225)
- feat(studio): standalone service presets, keep-alive adoption, exit notices, and usage examples (P2) (#224)
- feat(studio): redesign sidebar, services home, library, and benchmarks list (P1) (#223)
- feat(studio): add About tab in Settings with build metadata (#222)
- feat: support standalone model serving from CLI and Studio Models page (#221)

## 0.0.14

- chore(studio): remove unused isExtraModelRoot helper and TASKS.md (#219)
- test(studio): align e2e, ui tests, and docs with unified workspace directory
- refactor(studio-ui): expose only workspace directory in settings and allow in-place init
- refactor(studio-core): unify workspace directory derivation and remove legacy path settings
- fix(polystrata): rebind cross-install worker configs and align macOS SMC safety ceiling (#218)

## 0.0.13

- docs: document animated SVG report showcase in Studio and READMEs
- feat(studio): render animated SVG outputs in report detail WebView
- feat(report): export and validate svg_outputs in studio report
- fix(studio,cli): use ~/.inferyard/workspace and ~/.inferyard/results as default directories (#216)
- refactor(studio): remove redundant card detail folds (#215)
- fix: eliminate macOS local-engine per-request stall and auto-recover replaced dirty services (#213)
- fix(studio): move notification close button to top-right and auto-dismiss popups (#214)
- fix(studio): format resource curve values to 2 decimals and readable timestamps (#212)

## 0.0.12

- feat(studio): auto-upgrade outdated CLI on update and show banner only on failure (#210)
- fix: support local-engine workspace progress and harden macOS PolyStrata worker tracking (#209)
- feat(studio): replace raw release notes with release changelog links (#208)
- feat(studio): add i18n support, refresh documentation, and add PR copy/docs workflow (#207)
- docs(release): allow agent to execute release directly without preview confirmation (#206)

## 0.0.11

- style(studio): unify concentric corner radii and 4px grid in shared tokens and components (#204)
- fix: unblock local engine runs for zh-core-v2 and cache model asset hashes (#203)
- feat(studio): add minimize to system tray setting (#202)
- chore(tests): prune redundant implementation tests and keep product hypothesis & release gates (#201)
- ci: optimize workflows for runner concurrency, caching, and Linux unit coverage (#200)
- feat: upgrade hardware-aware starter recommendation UX and CLI ranking (#198)
- fix(studio): require minimum uv version before reusing for CLI install (#199)
- refactor(studio): streamline PolyStrata install card UI and merge header cancel action (#197)

## 0.0.10

- fix(studio): deduplicate PolyStrata preflight errors, localize failure stages, and fix notification and action copy (#195)
- feat(studio): support safe uninstall and disk cleanup for managed PolyStrata installations and model packs (#194)
- fix(studio): deduplicate PolyStrata GGUF/config models, improve display names, and auto-select for benchmark (#193)
- feat(cli,studio): unify PolyStrata 4-stage progress and recovery actions (#192)
- feat(studio): redesign starter card and PolyStrata setup drawer (#191)
- fix(cli,studio): pin PolyStrata source integrity (SHA-256/size) and refine proxy/mirror routing (#190)
- fix(studio): validate CLI version, upgrade outdated CLI, and classify progress_version mismatch (#188)
- fix(cli): align PolyStrata disk estimation and surface lightweight alternatives (#189)
- fix(cli,studio): decouple PolyStrata venv from Python 3.15 and align Linux preflight (#186)

## 0.0.9

- feat(studio): add automatic update discovery and one-click in-app update (#177)
- feat(studio): add light/dark theme mode switcher in Settings (#176)
- refactor(studio): remove logo and title from sidebar (#175)

## 0.0.8

- feat(release): add fast PR-compliant release workflow and agent skill (#171)
- feat(studio): redesign engine status card with web UI link and unified header toggle (#170)
- refactor(studio): clean defensive and explanatory UI copy (#169)
- test(studio): update native preview XCUITest for PolyStrata starter recommendation (#168)
- feat(studio): wire hardware-aware starter recommendations, PolyStrata UI flows, previews, and docs (#167)
- feat(studio): integrate PolyStrata engine catalog, managed setup, lifecycle, and recommendation service (#166)
- feat(cli): add managed engine prepare-polystrata command with preflight and streaming progress (#165)
- feat(cli): add PolyStrata HTTP protocol adapter and service discovery support (#164)
- feat(cli): extend local-engine contracts, cross-platform installation, and hip backend schema for PolyStrata (#163)
- feat(cli): add hardware-aware starter engine and model recommendation (#155) (#162)
- feat(cli): enhance cross-platform hardware detection (#154) (#161)
- docs: add macOS quarantine removal step after Studio install (#153)

## 0.0.7

- Redesigned Studio UI onto a unified design system with semantic color tokens, surface materials, concentric radii, drawer overlays, unsaved-form guards, and an in-app toast and notification inbox.
- Unified CLI asset scanning, added a local engine setup wizard and acquire diagnostics, and upgraded benchmark execution with streaming download progress and task ergonomics.
- Added model URL resolution, mirror support, scoped download proxy settings, multi-root asset management, directory models, and multi-shard GGUF acquisition.
- Added an extensible multi-engine catalog and a redesigned Studio Downloads page.
- Introduced the new InferYard A3-2 brand identity across vector marks, multi-platform desktop icons, macOS runtime Dock icon, Studio sidebar header, and READMEs, and streamlined the macOS `.dmg` to contain only `InferYard Studio.app` (with bundled `AppIcon.icns` and `LICENSE`) and the `/Applications` shortcut.

## 0.0.6

- Streamlined Studio UI, lightweight editable dev mode (`mise run dev`), version-based identity without forced source/corpus/resource hash locks, and a single tag-triggered `release.yml` workflow.

## 0.0.5

### Added

- Native Browse... controls on Studio Settings path fields, including the local
  installation declaration. Picking writes only the draft, cancelling changes
  nothing, and a picker failure is reported next to that field so typing stays
  possible.
- A 任务 sidebar entry that only switches pages. Running work keeps showing its
  progress, an idle page keeps the prepared model, engine and evaluation set,
  and 新任务 keeps its confirm-and-reset behaviour.
- Inline confirmation for destructive actions: new task, cancel run, cancel
  task, stop service, cancel download and the orphan stop. Each prompt states
  what is cancelled and what stays, and re-reads its target before dispatch, so
  a finished run, stopped engine or completed download dispatches nothing.

### Changed

- Studio now ships a macOS `.dmg` containing the app and an `/Applications`
  shortcut, and a Windows `.exe` installer with per-user installation by default
  and an uninstaller. Linux remains a `.tar.gz` archive. Release CI mounts the
  DMG, installs and removes the Windows application, and checks the packaged
  command boundaries on their native runners.
- Studio reports lead with their recorded model and keep identifiers, paths and
  raw codes in a fold. Cards read 答案通过, 请求完成, 完成请求耗时（中位） and
  服务进程内存（采样峰值）; throughput labels state their threshold and
  sequential-batch scope, and output intervals keep saying that blocks are not
  tokens. Missing measurements keep a stated reason instead of showing zero.
- The Models page is a read-only inventory of installed models, installed
  engines and the running-service card. The duplicated picker, combination
  panel and new-task shortcut were removed, leaving the task page as the only
  selection entry.
- Studio reduces pass rates the way the CLI does: an execution failure stays in
  the denominator and an unscorable case withholds the rate with a reason, so a
  sealed plan with three passes and one failure reads 3 / 4 rather than 100%.
  A run counts as complete only when it stopped with `plan_finished`.
- Dropdowns keep the field name as their accessibility label and export the
  chosen option as the value, so a screen reader hears both.
- Internal: pruned tests that only pinned implementation shape, duplication or
  style, keeping product/logical hypotheses and packaging/release guarantees.
  The root, Studio and CLI READMEs were rewritten around the Studio-first
  workflow.

### Compatibility and evidence boundaries

- This release changes no CLI contract: the public envelope remains
  `schema_version = 3`, report and comparison formats, exit codes and metric
  IDs are unchanged, and existing `studio.json` reports stay readable.
- Studio archive formats changed for macOS and Windows, but no release artifact
  inherits the previous candidate validation. Signed and notarized Studio
  distribution, native Windows/Linux UI coverage, notification delivery and
  long-context real-model measurements remain unverified.

Earlier releases (`0.0.1` – `0.0.4`) are archived in [docs/changelog-archive.md](docs/changelog-archive.md).

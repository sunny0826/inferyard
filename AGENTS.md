# AGENTS.md

默认使用简洁中文交流，代码标识符保持原样。README、CHANGELOG.md、Git 提交信息与 PR 使用英文。

> 本项目目前还在高速迭代中，每个版本都可能有破坏性更新；演进架构、Schema 或命令接口时优先清理到位，无需默认保留无用的历史兼容包袱。

## 仓库结构

| 目录 | 职责 |
| --- | --- |
| `benchmarks/` | 独立测评题集目录（唯一真相源），包含 `catalog.json` 与 `bundles/*.json`，打包时自动映射进 CLI 包内 |
| `cli/` | Python CLI（`inferyard`），负责测评执行、原始证据落盘、离线核验与 `studio.json` 报告生成（`schema_version = 3`） |
| `studio/` | MyGo 原生桌面应用（Go，独立 module `inferyard/studio`），消费 `core.Service` 与 `studio.json`，无前端构建步骤 |

CLI 源码位于 `cli/src/inferyard/`：业务模块不依赖 `cli/` 入口；帮助、版本与 schema 查询不得加载实时后端；安装态资源从包内读取，不依赖源码目录。遵循 Ruff 规则（Python 3.15，100 列），单文件尽量保持在 ~500 行以内。

## 环境与验证命令

版本由 [mise.toml](mise.toml) 固定，勿混用系统 Python 或全局 pip。CLI 命令在 `cli/` 目录执行，Studio 命令在 `studio/` 目录执行（根级 `mise` tasks 已内置目录切换）：

```bash
# CLI（在 cli/ 执行，或根级 mise run test:unit / mise run test）
mise exec -- uv run --frozen pytest tests/unit -q
mise exec -- uv run --frozen pytest -n auto -q
mise exec -- uv run --frozen ruff check src tests scripts
mise exec -- uv run --frozen python scripts/export_schemas.py --check

# 统一回归入口（在仓库根执行；INV-* 覆盖清单见 tools/regression_manifest.json）
mise run regress:fast       # L0：PR 级门禁 + 工具与 INV-* 清单自检
mise run regress:local      # L1：L0 + CLI 全量 pytest + Studio 单遍单测/预览 + Studio 真 CLI E2E
mise run regress:hardware -- --list  # L2：按需本机真机与 macOS 原生 UI 套件

# Studio（在仓库根执行 mise tasks；test:studio:all 单遍覆盖单测与 ui_debug 预览；test:studio:e2e 跨平台运行并先同步本仓库 CLI）
mise run test:studio
mise run test:studio:preview
mise run test:studio:all
mise run test:studio:e2e

# macOS 原生 UI E2E（需已登录桌面与完整 Xcode，在仓库根执行）
mise run test:studio-ui
mise run test:studio-ui:full
```

修改对外边界 schema 定义（`bundle`、`config_input`、`context_speed_result`、`engine_check`、`manifest`、`matrix_plan`、`matrix_summary`、`serve_plan`、`studio_report`）后，运行 `scripts/export_schemas.py` 重新生成，不要手改生成产物。

## 工程原则（以代码为准，避免文档驱动内耗）

- **全仓中英术语统一**：Studio 双语词条（`en` / `zh-Hans`）、CLI 输出、文档与 `report/` 测评报告统一遵循 [report/glossary.md](report/glossary.md)，避免同义词分裂、缩写混用或口语黑话（由 `mise run lint:copy` 与 `mise run check:fast` 校验）；测评报告正文不重复展开术语解释。
- **代码即真相源**：不强制为功能改动补写 ADR、长篇契约或镜像子系统文档；仅在用户入口（README、安装指南）受影响时同步更新。
- **严谨性留在后端与 Schema，不泄漏为 UI 免责文案**：
  - 后端/数据层保持真实严谨：缺测保持 `null`（不补 `0`），不覆盖原始运行目录与证据，保留安全停止与进程所有权检查。
  - Studio UI 只清晰呈现数据、状态和必要操作引导，**不要在界面上平铺防御性免责声明或重复解释底层实现边界**；确需交代的指标口径统一收进折叠区或简短标签。
- **测试测行为与语义，不锁死文案字面**：测试验证数据完整性、状态流转与隔离边界，避免用整句防御性文案作为测试断言。
- **Studio 界面设计规范**：修改 Studio 页面布局、字阶、配色、图标或壳层导航时，遵循 [DESIGN.md](DESIGN.md)（紧凑原生桌面密度、Geist 字体 + Remix Icon 线性图标、五档字号缩放、左侧边栏顶部统一返回导航）。
- **Studio 预览与正式共用页面代码**：预览实现与 fixture 仅进入 `ui_debug && !release` 构建，不执行真实 IO 或持久化用户配置；正式构建与 `ui_debug,release` 拒绝 `--debug-ui`。
- **安全与隐私底线**：凭据仅通过 `endpoint.api_key_env` 引用且落盘脱敏，不提交模型权重、引擎二进制、真实设备配置、缓存或凭据。不自动重启模型服务，不静默越过主机锁或身份校验。
- **避免过度防御**：不为极低概率的假设性边界堆砌复杂度；先确认实际场景与收益再扩展。

<!-- pluvy skill pointer -->
When adopting, configuring, or running pluvy, or triaging its findings,
first read `.agents/skills/pluvy/SKILL.md` and follow it.

<!-- multi-platform-e2e skill pointer -->
执行跨平台真机多端联调或新增 Windows / macOS / Linux 多端 E2E 测试时，先读取并遵循 `.agents/skills/multi-platform-e2e/SKILL.md`。

<!-- multi-node-benchmark skill pointer -->
执行 Windows / macOS / Linux 多端批量测评（由本机派发到 `San3an-win`、`64G`、`omarchy`）时，先读取并遵循 `.agents/skills/multi-node-benchmark/SKILL.md`。

## 发布流程

执行发版或发版预演时，先读取并遵循 `.agents/skills/release/SKILL.md`：

- 入口命令：`mise run release <target>`（默认 `patch`，支持 `minor` / `major` / `X.Y.Z`、`--notes`、`--prepare-only`、`--dry-run`）。
- `.github/workflows/release.yml` 的 `Studio (darwin-arm64)` 优先使用 `64G` 本地 self-hosted runner（`/Users/xd/actions-runner/run.sh`），未在线时自动回退默认 `macos-15`；正式发版前按需启动，发布完成后关闭（不要常驻）。
- 必须在干净且已同步 `origin/main` 的 `main` 分支运行；收到用户明确发版指令后，Agent 直接执行 `mise run release <target>` 发布，无需先跑 `--dry-run` 等待二次确认（仅在存在前置阻塞项或用户明确要求预演时停下汇报）。
- 流程通过仓库所有者 `gh` 账号自动同步 4 处版本号与 `cli/CHANGELOG.md`、提并 squash 合并发布 PR、推送 `vX.Y.Z` tag，由 `.github/workflows/release.yml` 自动拼装 Release Notes 并直接发布正式 GitHub Release 与 PyPI（不产生 bot 提交）。

## 交付规则

- 交付改动必须先建分支，不直接提交到 `main`；通过相关检查后保留在本地提交。
- **每次提交 PR 前必须执行文案与文档检查**（遵循 [CONTRIBUTING.md](CONTRIBUTING.md) 与 [.github/PULL_REQUEST_TEMPLATE.md](.github/PULL_REQUEST_TEMPLATE.md)）：
  - 若改动涉及 Studio 用户可见文本，必须同步更新 `studio/internal/l10n/locales/<domain>/{en,zh-Hans}.json`（禁止硬编码中/英文 UI 字符串），并运行 `mise run test:studio` 与 `mise run test:studio:preview` 校验中英文 key/占位符一致与无硬编码中文回归。
  - 若改动影响 CLI 命令/参数、Studio 页面/导航规范/设置、安装/运行/发版流程或指标口径，必须同步检查并更新对应文档（`README.md` / `README.zh-CN.md`、`studio/README.md`、`DESIGN.md`、`cli/README*.md`、`cli/docs/*`、`studio/tests/ui/README.md`），并确保相对链接有效；若确无文档影响，在 PR 清单中显式确认。
- 除执行用户明确下达的发版流程外，未经用户明确同意，不执行 `git push`、创建/合并/关闭 PR 或推送发布 tag。PR 合并使用仓库所有者账号（GitHub 网页或本地 `gh` CLI），不允许 bot 作者提交。
- 报告变更时简要说明改动内容、实际运行的检查及未验证范围。

# TASKS — Config Sweep 片 1（本机 · 单引擎 · 单模型 · 参数网格）

- 来源：`PRD.md` v3 第 5 节「片 1」与第 8 节验收 1–9
- 分支：`feat/config-sweep`（目录 `~/codes/local-ai/inferyard-config-sweep`，用户确认在此开发）
- PRD-Advisor：[dddeec27](lody://session/dddeec27-9878-4c6f-a826-0969f0d00c68?workspace=jh731nqq74z6j0p3252qrjxryh8e707a)
- PRD-Reviewer：[8e806390](lody://session/8e806390-ce34-4b99-8bc1-b911a8e166bb?workspace=jh731nqq74z6j0p3252qrjxryh8e707a)

## 假设（经 Advisor 节点 (a) 修正）

1. 编排器放 core，直接组合 core 原语，不改 Dashboard 链路：起服务（不写预设、`LANAccess=false`）→ 等 `running`（失败取 `ServiceLogTail`）→ `PrepareLocalCandidates(ServicePID/Endpoint)` → `StartCandidateRuns(ExistingService, AllowSingleBundle)` → 等终态 → `CreateReport` → `StopManagedServiceAndWait`。
2. 指标取单套报告 `ReportRun` 经 `metricsForReportRun`；独占状态另取终态 `RunTask.Exclusivity`。
3. 硬件快照：开跑前同步 `RefreshDevice`，冻结 `hardware` 字段 + OS + 引擎版本（Registry）。
4. `sweep.json` 放工作区根 `sweeps/<sweep_id>/`，路径经 `Resolve` 校验。
5. 启动命令取进程实际 `Startup.Path + Args`，不反向拼装。
6. 内存剔除按单服务独占口径（批次开跑前会停掉其他服务）。
7. 片 1 不做第一轮、推荐卡、远端节点、硬件变化检测；速度下限仅存储与展示。
8. 批次占用队列时外部测评被拒绝（`sweep_active`）而非排队，PRD 6.5 已同步原因。
9. 本机候选测评（`run --config`）不在 CLI 批次内，History 不标可续测；中断的当前套从头重跑，PRD 6.5 已同步。
10. MLX-LM 的 standalone 启动不传上下文长度（`cli/src/inferyard/config/local_engines/launch.py`），上下文轴无实际效果；PRD 约束不改 CLI，片 1 sweep 只支持 llama.cpp 与 vLLM。

## 任务（每条附单测，完成门禁 `mise run test:studio`）

- [x] T01 `core/run_params.go`：`RunParams` ↔ `StandaloneStartRequest` 无损往返（含显式 `f16`、`-fa on/off/auto`、任意合法候选值）；调优档取值移入 core；抽屉改用它，生成参数逐字段不变。验收 8。
- [x] T02 `core/sweep_plan.go`：基准 + 参数轴 → 网格；上限 24；无效组合（量化 V 需 FA）；内存超限剔除（独占口径，带预估与可用值）。验收 1、2。
- [x] T03 `core/sweep_store.go`：`sweep.json` 模型、原子写入、读取与列表；硬件快照（含 OS、引擎版本）。验收 9。
- [!] T04 `core/sweep_runner.go` + `core/sweep_target.go`：串行状态机（本机目标）；不写预设的起服务入口；采集实际启动命令；批次互斥（外部测评、续测、起停服务返回 `sweep_active`，批次自身可起停服务）；失败继续、取消清理、重开标「已中断」可继续（已跑完的套补报告，跑到一半的套从头重跑）；开跑前检测已运行服务。验收 3、4、5。
  - 5 轮审查后未通过（最后提交 `80eec269`），主流程（串行、失败继续、取消、中断继续、批次锁）已实现并有测试。未解决：
    1. 保存首份记录期间：Studio 退出被记为 cancelled（应可继续），`ContinueSweep` 期间用户取消被记为 interrupted（应为 cancelled）。
    2. `dropPreparedSweep` 写盘失败时只返回 `cancelled`，磁盘残留 `running`，重开显示可继续。
    3. 内存预算不加回 `stopping` 中服务的占用，确认停服时可跑候选可能被提前剔除。
    4. 首次 `PlanSweep` 已判定全部无效时仍先采集硬件，硬件超时会盖掉 `sweep_nothing_to_run`。
    5. 取消批次不会终止它触发的 `device-check` 子进程（`RefreshDevice` 使用 `s.ctx`）。
    6. 已封存但缺 `events.jsonl` 的运行被扫描为 `partial`，`RunComplete` 返回未完成，已跑完的套会被重跑。
- [!] T06 `pages/sweep_launcher.go`：入口 Benchmarks → New Benchmark →「最佳配置」；基准（命名预设 / 调优档快填）、参数轴、预览套数与剔除原因；已运行服务确认弹窗；文案 `l10n/locales/sweep`。
  - 5 轮审查后未通过（最后提交 `227bf212`），启动器主流程（基准/现填、参数轴与自定义值、预览与耗时估算、停服确认清单、中英文文案）已实现并有测试。未解决：
    1. `ContinueSweep` 遇到 `RunPath` 目录存在但扫描报 `run_unreadable` 时未先中断，仍停服后再中止。
    2. 预设混用 `--gpu_memory_utilization 0.75 --gpu-memory-utilization 0.90` 重开服务抽屉后，`0.90` 提入控件而 `0.75` 排到末尾导致生效值变为 `0.75`。
    3. 抽屉对 `--kv_cache_dtype fp8` 下划线写法未规范化导致内存估算与网格结论不一致。
    4. 远端 vLLM 抽屉预览与远端节点 `service_args.py` 对下划线参数合并顺序不一致。
    5. 引号外去除 `\` 转义后，POSIX 手填 `--mmproj /models/Vision\ Kit/mmproj.gguf` 被拆为两项。
    6. POSIX 命令预览 `formatShellCommand` 未对 glob 字符（如 `[`、`]`）加引号，zsh 下 `--alias qwen[8b]` 触发 `no matches found`。
    7. 服务抽屉参数冲突检测未包含 `--device-memory-utilization` 别名。
    8. `pages/services_params_cmd.go` 遗留无调用方函数 `hasForbiddenExtraPrimaryFlags`。
- [!] T07 `pages/sweep_result.go`：进度与结果页（硬件摘要、速度下限、参数列 + 指标列、展开启动命令、查看报告、受干扰标签）；Benchmarks 列表展示进行中 / 已中断批次与「继续」；存为预设（默认 `best-<短id>`、不覆盖默认、重名确认）。验收 5、6、7。
  - 5 轮审查后未通过（最后提交 `5cf8df45`），结果页、离线只读、原子预设保存、命令安全复制、旧记录报告回填、继续停服预检与取消已实现并有测试。未解决：
    1. 停服继续期间关闭 Studio 窗口：窗口先取消 `continueCtx` 且若早于 `Service.Shutdown`，`cancelPreparedContinue` 会误判为用户取消并把待跑项写成 `skipped`。
    2. 磁盘预检阶段点击「取消批次」：`ContinueSweep` 在占锁前直接返回 `cancelled`，未将磁盘批次标为 `cancelled`/待跑项标为 `skipped`。
    3. 取消状态写盘失败时（批次目录只读）：`persistSweep` 失败后仍释放锁并返回 `cancelled`，未向用户暴露写盘错误。
    4. 非可执行权限（如 `0644`）的本地安装引擎二进制文件在 macOS/Linux 上仍能通过 `os.Stat` 预检。
    5. 已打开的旧批次从不可读恢复后，若列表刚读到而按需 `LoadSweep` 复读瞬间断开磁盘，页面已清除 `loadError` 仍短暂展示列表缓存。
    6. Windows `cmd /V:ON`（启用延迟变量展开）下，仅含 `!` 不含 `"`/`%` 的字面别名（如 `!USERNAME!`）未做 caret 转义。
- [!] T05 Run History「Sweep」标签：批次运行带标签，点击跳批次结果页。
  - 第 4 轮审阅后仅余 1 条边界（批次目录保留但 `sweep.json` 被移除时，`openSweep` 遇 `not_found` 立即返回与刷新后的抽屉未知态不一致）；已修复并通过全部单测与预览测试，因 Lody 16-hop 委托链上限预留最后 1 跳给 `PRD-Advisor` 节点 `(d)` 全局终审而未再发 Reviewer 复审。
- [!] T08 预览 fixture（`ui_debug && !release`）：配置 / 进行中 / 部分失败 / 完成；`test:studio:preview` 通过。
  - 第 1 轮审阅提出 4 项问题（独立预览报告、主操作纯内存响应、命令补齐 `--n-gpu-layers`/`--threads`、完成态 3 条历史记录与时间戳对齐）；已全部修复并通过 `test:studio:preview`（含亮/暗主题、零 IO 与交互断言）及 `ui_debug,release` 隔离构建检查，因委托链预算上限未再发 Reviewer 复审。
- [!] T09 文档同步（`studio/README.md`、`README*.md` 涉及处）与真机冒烟：≤2B GGUF + llama.cpp 做 2×2 网格。
  - 文档已同步且已在真实本机（`/opt/homebrew/bin/llama-server` build 10566 + `SmolLM2-135M-Instruct-Q4_K_M.gguf` + `inferyard 0.0.27`）完整跑通 2×2 网格冒烟（3 套 `zh-core` 实跑出报告 + 1 套 `off+q8_0` 剔除 + 零服务残留 + 存为预设）。第 1 轮审阅提出的 5 项断言与文档措辞加固（精确按指定模型筛选、启用冒烟缺依赖报错、校验 3 套参数差异与剔除轴值、按指标选优保存并回读逐字段校验、`studio/README.md` 区分本机与远端视图）已全部修复并通过 `check:fast` / `test:studio` / `test:studio:preview`，因委托链预算上限未再发 Reviewer 复审且加固后的冒烟断言未再耗时重跑真机第二遍。

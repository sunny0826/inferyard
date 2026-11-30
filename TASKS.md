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
- [ ] T04 `core/sweep_runner.go` + `core/sweep_target.go`：串行状态机（本机目标）；不写预设的起服务入口；采集实际启动命令；批次互斥（外部测评、续测、起停服务返回 `sweep_active`，批次自身可起停服务）；失败继续、取消清理、重开标「已中断」可继续（已跑完的套补报告，跑到一半的套从头重跑）；开跑前检测已运行服务。验收 3、4、5。
- [ ] T06 `pages/sweep_launcher.go`：入口 Benchmarks → New Benchmark →「最佳配置」；基准（命名预设 / 调优档快填）、参数轴、预览套数与剔除原因；已运行服务确认弹窗；文案 `l10n/locales/sweep`。
- [ ] T07 `pages/sweep_result.go`：进度与结果页（硬件摘要、速度下限、参数列 + 指标列、展开启动命令、查看报告、受干扰标签）；Benchmarks 列表展示进行中 / 已中断批次与「继续」；存为预设（默认 `best-<短id>`、不覆盖默认、重名确认）。验收 5、6、7。
- [ ] T05 Run History「Sweep」标签：批次运行带标签，点击跳批次结果页。
- [ ] T08 预览 fixture（`ui_debug && !release`）：配置 / 进行中 / 部分失败 / 完成；`test:studio:preview` 通过。
- [ ] T09 文档同步（`studio/README.md`、`README*.md` 涉及处）与真机冒烟：≤2B GGUF + llama.cpp 做 2×2 网格。

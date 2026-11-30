# TASKS — Config Sweep 片 1（本机 · 单引擎 · 单模型 · 参数网格）

- 来源：`PRD.md` v3 第 5 节「片 1」与第 8 节验收 1–9
- 分支：`feat/config-sweep`（目录 `~/codes/local-ai/inferyard-config-sweep`，用户确认在此开发）
- PRD-Advisor：[dddeec27](lody://session/dddeec27-9878-4c6f-a826-0969f0d00c68?workspace=jh731nqq74z6j0p3252qrjxryh8e707a)
- PRD-Reviewer：待建

## 假设（查不到时取的默认）

1. 每套测评流程复用 Dashboard 本地链路：`StartStandaloneEngine` → `PrepareLocalCandidates(ServicePID/Endpoint)` → `StartCandidateRuns(ExistingService)` → 轮询 `RunTasks` → CLI `report` 生成单套报告 → `StopManagedServiceAndWait`。
2. 指标取单套报告的 `ReportRun`，经 `metricsForReportRun` 得到 `ReportCompareMetrics` 并快照进 `sweep.json`。
3. 硬件快照取 `Service.Device().Snapshot` 的 `hardware` 字段原样冻结。
4. `sweep.json` 放在工作区根 `sweeps/<sweep_id>/`（与 `service-presets.json` 同根）。
5. 片 1 不实现第一轮、推荐卡、远端节点、硬件变化检测。

## 任务

- [ ] T01 `core/run_params.go`：`RunParams` 结构化参数 ↔ `StandaloneStartRequest` 无损往返；调优档取值移入 core；抽屉改用它。验收 8。
- [ ] T02 `core/sweep_plan.go`：基准 + 参数轴 → 网格；上限 24；无效组合（量化 V 需 FA）；内存超限剔除（带预估与可用值）。验收 1、2。
- [ ] T03 `core/sweep_store.go`：`sweep.json` 模型、原子写入、读取与列表；硬件快照冻结。验收 9。
- [ ] T04 `core/sweep_runner.go` + `core/sweep_target.go`：串行状态机（本机目标）；失败继续、取消清理、重开标「已中断」并可继续；开跑前检测已运行服务。验收 3、4、5。
- [ ] T05 Run History「Sweep」标签：批次运行带标签，点击跳批次结果页。
- [ ] T06 `pages/sweep_launcher.go`：入口 Benchmarks → New Benchmark →「最佳配置」；基准（命名预设 / 调优档快填）、参数轴选择、预览套数与剔除原因；已运行服务确认弹窗；文案 `l10n/locales/sweep`。
- [ ] T07 `pages/sweep_result.go`：进度与结果页（硬件摘要、参数列 + 指标列、展开启动命令、查看报告、受干扰标签）；存为预设（默认 `best-<短id>`、不覆盖默认、重名确认）。验收 6、7。
- [ ] T08 预览 fixture（`ui_debug && !release`）：配置 / 进行中 / 部分失败 / 完成；`test:studio:preview` 通过。
- [ ] T09 文档同步（`studio/README.md`、`README*.md` 涉及处）与真机冒烟：≤2B GGUF + llama.cpp 做 2×2 网格。

# TASKS: Studio 本机与远端节点操作体验统一方案

来源：[PRD.md](PRD.md)
工作分支：`feat/unify-node-ux`（单功能分支串行交付，不使用 worktree）

## 团队会话记录
- `PRD-Advisor` sessionId: `51bbc4bb-34da-4d56-974c-f955d3f493c6`
- `PRD-Reviewer` sessionId: `9c6443c6-285a-4c93-808a-937cc83c1b83`

## 约束与假设
1. 所有新增与拆分代码文件保持 ≤ 500 行（配置文件除外）。
2. Studio 所有用户可见文案写入 `studio/internal/l10n/locales/<domain>/{en,zh-Hans}.json`，禁止硬编码。
3. 本机直连执行路径保持不变，不改造成本地常驻 NodeAgent。
4. CLI 模块遵守 `.pluvy/pluvy.json` 架构边界，不从 `platforms/`、`config/`、`application/` 导入 `inferyard.cli.*`。
5. 若对外边界 Schema 发生字段新增，使用 `cli/scripts/export_schemas.py` 重新生成，不手改生成产物。
6. 未经用户明确授权，不执行 `git push` 或创建 PR；每条任务过审后本地 `git commit`。

---

## Stage 1：模型库与引擎更新统一

- [x] **T01：CLI 协议常量扩展 + 远端引擎元数据扫描 + Go `asset-scan.v1` 白名单同步**
  - `cli/src/inferyard/contracts/node_protocol.py`：新增 `METHOD_JOB_SPEED_RESULT = "job.speed_result"` 及 `candidate_run` / `context_speed` 动作常量。
  - 新增 `cli/src/inferyard/platforms/engine_scan_meta.py`：提取 `installation.json`（含受管 `venv` 实时包版本 `mlx-lm`/`vllm`）与 `engine-prepare.json`/`runtime-receipt.json` 的 `family`、`version`、`distribution`、`install_mode`、`managed`、`deletable`。
  - 修改 `cli/src/inferyard/platforms/asset_scan.py`（压至 ≤ 500 行）与 `cli/src/inferyard/node/model_roots.py` 注入引擎元数据；同步扩展 `studio/internal/inferyard/assets.go` 的 `ScannedEngine` 可选字段与 `assetScanEngineKeys` 白名单；同步更新边界 schema（如受影响）。
  - 补齐 CLI 与 Go `internal/inferyard` 单测，跑通 `pytest tests/unit -q`、`ruff check`、`export_schemas.py --check`、`go test ./internal/inferyard/...`。

- [x] **T02：CLI 引擎一键更新（`node.download_start` 扩展 `upgrade` / `replace_path`）与删除互斥**
  - 修改 `cli/src/inferyard/node/download_manager.py`、`agent.py`、`rpc.py`（均保持 ≤ 500 行）：
    - `node.download_start` 支持 `upgrade: bool`、`replace_path: str | null`；
    - `managed_venv`（`mlx-lm` / `vllm`）：原地 `uv pip install --upgrade --python <venv_py> ...`，升级后刷新 `installation.json` 版本记录并推送 `download.updated`；
    - `binary`（`llama-cpp` 等）：安装新版本至 `engines/<family>-<new_release>`，成功后在无活跃服务/任务占用且满足受管目录与证据保护前提下复用 `_delete_managed_engine_dir` 安全清理 `replace_path`；
    - `agent.py` 向 `NodeDownloadManager` 传入 `supervisor` 与 `jobs`；`node.asset_delete` 与 `replace_path` 清理均检查 `jobs.has_active_jobs()`（返回 `run_active`）与活跃服务占用。
  - 补齐 CLI 单测并跑通。

- [x] **T03：Studio Core 统一资产与引擎更新投影（`node_library.go` & `engine_updates.go`）**
  - `studio/internal/remote/api.go`：补充 `MethodJobSpeedResult = "job.speed_result"`。
  - `studio/internal/core/engine_updates.go`：抽离平台参数化纯函数 `evaluateEngineUpdates(engines, checks, remoteReleases, targetPlatform)`，供本机与远端复用。
  - 新增 `studio/internal/core/node_library.go` 与 `node_library_updates.go`：实现 `NodeRegistry(nodeID)`、`CheckNodeEngineUpdates(ctx, nodeID)`、`UpdateNodeEngine(ctx, nodeID, engineName)`；扩展 `NodeDownloadStartRequest`（`Upgrade`、`ReplacePath`）。
  - 补齐 Go 单测，跑通 `mise run test:studio`。

- [!] **T04：Studio Pages 统一模型库视图（`libraryView`）与 `target_adapter.go` 基础**（第 5 轮复审后留痕：已修复 r5 指出的 `confirm.go` 远端取消下载校验、`rpc.py` 相对工作区 `delete_path` 解析与 `remoteEngineExactBuildInstalled` Prism 发行版区分；剩余观察项为下载队列与详情抽屉进一步合并为单一渲染组件而非在 `target_adapter.go` 内分流）
  - 新增 `studio/internal/pages/target_adapter.go`：封装当前激活节点（`local`/`remote`）的统一读取投影（`activeRegistry()`、`activeDevice()`、`activeDownloads()`、`activeEngineUpdates()` 等）与节点切换瞬态重置。
  - 改造 `studio/internal/pages/window_helpers.go`（`case "library"` 移除 `remoteLibraryView` 分流）与 `library*.go`：共用「推荐 / 模型 / 引擎」Tab、硬件折叠卡、下载队列与详情抽屉；远端离线顶部紧凑提示条；添加模型目录按节点分流（本机目录选择器 / 远端路径输入弹窗）；已装引擎统一展示版本与一键更新，本机保留注册向导与 Homebrew 提示。
  - 删除/精简 `nodes_remote_library.go` 与 `nodes_remote_library_tabs.go`，同步更新 `preview_nodes.go`、`nodes_test.go`、`preview_nodes_test.go` 及 `l10n` 中英文词条。
  - 跑通 `mise run test:studio` 与 `mise run test:studio:preview`。

---

## Stage 2：运行模型（服务）统一

- [x] **T05：CLI 服务监管增强（完整启动参数 + HTTP 就绪探测 + 进程树内存采样）**
  - 新增 `cli/src/inferyard/node/service_probe.py`：封装 HTTP `/health` & `/v1/models` 就绪轮询（250ms 间隔、默认 180s 超时、提取 `served_model`）与进程树 RSS（及可用 GPU 显存）3s 采样（变化 >= 16 MiB 推送）。
  - 修改 `cli/src/inferyard/node/service_supervisor.py`：对齐 `StandaloneStartRequest` 参数（`model_name`、`engine_name`、`lan_access`、`context_size`、`gpu_layers`、`threads`、`extra_args`），在 Python 侧校验并改写 `argv`（`lan_access` 控制 `0.0.0.0` vs `127.0.0.1`，健康探测恒走 `127.0.0.1`）；实现 `starting -> HTTP 就绪 -> running` 状态机，提前退出走 `_mark_exited` 推送 `service.exited`（附 `log_tail`）；`_load_receipts` 将 `"starting"` 纳入进程身份核验；绝不自动重启。
  - 补齐 CLI 单测并跑通。

- [x] **T06：Studio Core 统一服务与预设管理（`node_services.go`）**
  - 新增 `studio/internal/core/node_services.go`：`ServicePresets` 支持按 `(nodeID, model, engine)` 记忆最近启动参数（本机保持原 key 兼容）；提供 `StartTargetService`、`StopTargetService`、`TargetServiceLogs` 统一路由；在 `decodeRemoteService` 中将 `memory_bytes` 转换写入 `EngineState.RuntimeMemoryGB`，并解码 `served_model`、`model_name`、`engine_name`、`state`。
  - 补齐 Go 单测，跑通 `mise run test:studio`。

- [x] **T07：Studio Pages 统一服务页与参数抽屉（`servicesView` + 内嵌远端隧道栏）**
  - 扩展 `target_adapter.go` 接入 `activeManagedServices()` 等服务投影与动作分发。
  - 改造 `window_helpers.go`（`case "services"` 移除 `remoteServicesView` 分流）、`services.go`、`services_params_drawer.go`、`services_multi.go`：共用「启动模型」参数抽屉（下拉选模型/兼容引擎、上下文预设、显存预算、GPU 层数/线程/额外参数）；受管服务卡片统一展示 `starting -> running`、内存占用、日志、修改参数、「去测评」、停止确认；远端服务卡底部内嵌 `remoteTunnelBar`（未开隧道提示先开隧道，开启后使用 `127.0.0.1:1800x`）；本机保留外部服务发现与孤儿服务恢复。
  - 精简 `nodes_remote_services.go` 移除重复页面，保留隧道组件；同步更新 `preview_nodes.go`、受影响单测及 `l10n`，跑通 `mise run test:studio` 与 `mise run test:studio:preview`。

---

## Stage 3：一键测评 + Context Speed + 自动报告统一

- [x] **T08：CLI 远端标准测评一键编排与实时进度流（`job_orchestrator.py`）**
  - 新增 `cli/src/inferyard/node/job_orchestrator.py`：实现 `action = "candidate_run"` 编排（`preparing` → `starting_engine` 校验 `reuse_service_id` 或启停临时受管服务 → `binding` → 串行 `execute_async` 期间 250ms 增量 tail `events.jsonl`/`memory.jsonl` 推送 `job.progress`，其中 `resources` 对齐 `core.ResourceSample` 指标格式 → 完成后自动 `export_report` 并在最终 `job.updated (state="done")` 附带 `remote_report_id`）。
  - 修改 `cli/src/inferyard/node/job_runner.py` 路由 `candidate_run`，保留原 `config_paths`/`resume`/`rerun` 兼容与取消/互斥保护。
  - 补齐 CLI 单测并跑通。

- [x] **T09：CLI 远端 Context Speed 编排与结果查询（`job_context_speed.py` + `job.speed_result`）**
  - 新增 `cli/src/inferyard/node/job_context_speed.py`：实现 `action = "context_speed"` 编排（`preparing` → `binding` → `planning` → `measuring` 5 轮更新 `completed = 1..5` → `reading` 校验落盘 `state_dir/jobs/<job_id>/context_speed_result.json` → `done` 回收临时服务）。
  - 修改 `cli/src/inferyard/node/job_runner.py` 与 `cli/src/inferyard/node/rpc.py` 接入 `context_speed` 与 `job.speed_result` RPC。
  - 补齐 CLI 单测并跑通。

- [x] **T10：Studio Core 统一测评、资源缓存、Context Speed 与自动报告同步（`node_benchmarks.go` & `node_runtime.go`）**
  - 在 `studio/internal/inferyard/context_speed.go` 提供针对 `ContextSpeedResult` 文档本体的校验解析入口（复用 `speedShape` 与 `validSpeedResult`）。
  - 新增 `studio/internal/core/node_benchmarks.go`：`RemoteNodeJob` 扩展保存 `Resources []ResourceSample` 与 `RemoteReportID string`；实现 `NodeRunDetail`、`StartNodeCandidateBenchmark`、`StartNodeContextSpeed`、`ReadNodeContextSpeed`（优先本地缓存 `<configDir>/remote_speed/<nodeID>/<taskID>.json`，未命中 RPC 拉取并缓存）。
  - 修改 `studio/internal/core/node_runtime.go` 与 `node_sync.go`：处理 `EventJobProgress` 累积资源点；`EventJobUpdated` 刚进入 `"done"` 且含 `remote_report_id` 时后台自动 `SyncNodeReport` 并发出 `remote_report.imported`；`syncPeerRuntime` 按 `TaskId` 合并保留已有 `Progress`/`Resources`/`RemoteReportID`，对活跃任务补拉 `job.progress`，对已完成且本地缺缓存的 `remote_report_id` 补触发 `SyncNodeReport`。
  - 补齐 Go 单测，跑通 `mise run test:studio`。

- [x] **T11a：Studio Pages 统一测评列表与新建测评向导（`benchmarks_list*` & `dashboard*`）**
  - 扩展 `target_adapter.go` 接入 `activeTasks()`、`activeTaskDetail(id)` 等测评投影与动作分发。
  - 改造 `window_helpers.go`（`case "benchmarks"` 移除 `remoteBenchmarksView` 分流）、`benchmarks_list.go`、`dashboard*.go`：共用新建测评向导（标准能力测评 / 上下文测速切换，下拉选当前节点模型/引擎/题集或上下文长度，`local_installation` 置灰不支持 Context Speed）；任务列表合并运行中/排队中/最近记录（含测评任务、Context Speed 与关联报告）。
  - 删除 `nodes_remote_forms.go`，精简 `nodes_remote_pages.go`（保留 `sidebarRemoteServiceRow` 与 `sidebarRemoteQueueRow`）。
  - 同步更新 `preview_nodes.go`、受影响单测及 `l10n`，跑通 `mise run test:studio` 与 `mise run test:studio:preview`。

- [x] **T11b：Studio Pages 统一实时详情页、Context Speed 页与远端报告页细节**
  - 改造 `detail*.go` 与 `context_speed*.go`：点开远端标准任务进统一 `detailView` 查看实时进度、阶段、RSS/VRAM 资源曲线与取消按钮；点开远端 Context Speed 任务进统一测速进度/结果图表页（离线可读缓存）。
  - 改造 `reports_remote.go`：源节点离线时隐藏 `Resume`/`Rerun` 按钮，移除旧手动输入 `report_id` 同步弹窗（`reports_sync.go`）。
  - 同步 `l10n`，跑通 `mise run test:studio` 与 `mise run test:studio:preview`。

---

## Stage 4：预览、国际化与全链路端到端验收

- [ ] **T12：预览场景补齐、全链路跨节点 E2E 测试与全门禁验证**
  - 补齐 `studio/internal/pages/preview_nodes.go`（及相关 preview fixture），覆盖统一模型库（含可更新引擎）、统一服务页（含运行中服务与隧道栏）、统一测评页（含实时曲线与 Context Speed）。
  - 扩展 `studio/tests/e2e/` 跨节点集成测试：下载/更新引擎 -> 选模型起服务 -> 标准测评出报告 -> Context Speed 测速。
  - 检查所有改动代码文件行数 ≤ 500 行、检查受影响文档是否需要同步、运行 `pluvy` 边界检查。
  - 跑通 `PRD.md` 第 7.3 节全部自动化验证门禁：
    - CLI：`pytest -n auto -q`、`ruff check src tests scripts`、`python scripts/export_schemas.py --check`
    - Studio：`mise run test:studio`、`mise run test:studio:preview`、`mise run test:studio:e2e`

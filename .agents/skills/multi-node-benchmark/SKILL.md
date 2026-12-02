---
name: multi-node-benchmark
description: "Orchestrate a multi-node batch benchmark from the coordinator machine to San3an-win (Windows), 64G (macOS), and omarchy (Linux) through Lody, then aggregate verified studio.json results. Use when the user asks for 多端/三端批量测评 or to dispatch batch benchmarks to these real machines."
---

# Multi-Node Batch Benchmark

本 skill 是 **agent 可直接调用** 的多端批量测评能力：本机只做**派发、巡检、门禁、汇总**，三端各自在隔离环境执行 CLI。不要把执行塞进本机会话同步等待。

## 直接调用方式

收到「多端批量测评 / 三端批测 / 由本机派发批量测评到 Windows、macOS、Linux」请求时，直接按本文件执行，不需要再写一份流程文档：

1. 复制 `references/run-spec.example.json`，按本轮目标填写。
2. 按「执行流程」逐步调用 Lody MCP 与 `inferyard` CLI。
3. 产出 `multi-node-report.json` 与 HTML 看板。

## 何时调用

- 用户要求跨 `San3an-win` / `64G` / `omarchy` 跑 `zh-smoke` 门禁 + `zh-core` 正式批测。
- 需要把三端结果汇总为统一报告。
- 不适用：单机单次测评；Studio Hub 配对 E2E（见 `../multi-platform-e2e/SKILL.md`）。

## 角色与机器

| 角色 | 机器 | 平台 | 职责 |
| --- | --- | --- | --- |
| 协调者 | `San3an.local`（本机） | macOS | 派发、巡检、门禁、汇总；不跑模型 |
| 节点 worker | `San3an-win` | Windows | W-1 / W-2 |
| 节点 worker | `64G` | macOS | M-A / M-B |
| 节点 worker | `omarchy` | Linux | L-1 / L-2 |

派发用 Lody Role `worker-fast`（独立运行验证与基准测量），并通过 `agentRoleMachineId` 指定目标机器；不要用本机 `worker` 角色，也不要在节点上再嵌套派发（Lody 因果链上限 16 跳）。

## 输入：run spec

最小字段：

- `run_id`：本轮唯一标识，所有输出目录都用它。
- `version`：三端必须一致的正式版本。
- `suite` / `smoke_suite`：默认 `zh-core` / `zh-smoke`。
- `reasoning_mode`：默认 `off`。
- `concurrency`：默认 `parallel`。
- `nodes[]`：`name`、`platform`、`profile`、`workspace`、`output_root`、`report_root`、`preflight`。

## 执行流程

### 0. 本机预检

1. `inferyard --version` 与 run spec 的 `version` 一致；本机 Studio 同版。
2. 本机工作区干净（如涉及仓库改动）；Studio `48860`（TCP/UDP）无异常残留。
3. 建立 `<run_root>/<run_id>/`，写入 `run-spec.json` 与 `ledger.json`。

### 1. 生成三端派发载荷

按 `references/node-payloads.md` 为每端生成一段**自包含消息**，必须包含：

- run_id、版本、题集、reasoning mode
- 该端 profile + 模型矩阵（见 `references/node-matrices.md`）
- 隔离 workspace / results / reports 绝对路径
- 精确命令骨架与 `inferyard verify` 要求
- 回报格式：`node_summary.json` + `studio.json` 路径或附件
- 停止条件与清理要求

### 2. 并行派发

每端创建独立会话（三端可并行）：

```text
lody_session_create:
  agentRoleId: "worker-fast"
  agentRoleMachineId: "<目标机器 id/名称>"
  useCurrentSessionAsParent: false
  workContext: {kind: "chat"}
  title: "<run_id> / <node> 批测"
  prompt: <该端载荷>
  operationId: "<run_id>-<node>-dispatch"
```

把返回的 session id 写入 `ledger.json`。需要续派已有节点会话时改用 `lody_session_chat`（同样带 `operationId`）。

> 同一 Studio Hub 对远端节点的 Sweep 必须串行；三端各自独立 CLI 批测可并行。不要与远端共用本机 Hub 端口或锁文件。

### 3. 异步巡检（不要同步等待）

- 用 `lody_session_status_many` 批量看状态；用 `lody_session_history` 读最近回传。
- 检查点：`preflight ack` → `smoke done` → `formal done`。
- 用本机定时器或 `lody_schedule` 设置检查点；不要紧循环轮询。
- Lody 返回的 Operation 只代表「已受理」，不代表任务完成；以会话最终回复和产物为准。

### 4. 门禁（逐端放行）

节点回传后核对：

- `inferyard --version` == run spec version。
- HostLock `dirty=false`，无残留 `llama-server` / `mlx_server` / `strata-poly`。
- 空闲内存/显存达到该端门槛（见 `references/node-matrices.md`）。
- 新架构/新引擎先过 `zh-smoke`(40)。
- 任一不达标：该端停止，其他端继续，记录阻塞项。

### 5. 正式批测

每端按矩阵逐组执行；每组必须：

```bash
inferyard run --config <bound>/config.toml --output-root <output_root>
inferyard verify --path <run_dir>
```

全部跑完后：

```bash
inferyard report --runs <run_dir...> --out <report_root>/studio.json
```

节点额外写 `node_summary.json`（字段见下）。完整 CLI 流程以 `cli/docs/installation.md` 为准。

### 6. 回收与汇总

- 优先让节点回传 `node_summary.json`（小文件可直接贴消息）；`studio.json` 用 `lody_upload` 附件或共享路径，禁止假设跨机共享目录。
- 协调者核对：`verify` 通过数 == trial 数；缺测保持 `null`，不要补 `0`。
- 汇总为 `<run_root>/<run_id>/multi-node-report.json`，并生成 HTML 看板（big pictures, few words）。
- 排名口径：同题集、同 reasoning mode；`llama.cpp` 用 `decode_tokens_per_second`，混合引擎标注统一输出吞吐口径；缺速度/通过数的 trial 标 `Unranked`。

### 7. 收尾

- 停止远端服务；确认 HostLock `dirty=false`、无残留进程。
- macOS 若改过 `iogpu.wired_limit_mb`，执行 `sudo sysctl iogpu.wired_limit_mb=0` 恢复。
- 汇报：三端产物路径、verify 通过率、未验证项。

## 产物契约

### node_summary.json

```json
{
  "schema_version": 1,
  "run_id": "multi-node-20261202",
  "node": "San3an-win",
  "platform": "windows",
  "inferyard_version": "0.0.31",
  "profile": "W-1+W-2",
  "studio_report": "D:\\inferyard\\reports\\multi-node-20261202\\studio.json",
  "trials": [
    {
      "engine": "Prism CUDA 12.4",
      "model": "Qwen3-8B-Q4_K_M",
      "context": 8192,
      "flash_attention": "on",
      "kv": "q8_0",
      "suite": "zh-core",
      "reasoning_mode": "off",
      "score": 98,
      "total": 120,
      "decode_tokens_per_second": 48.3,
      "output_tokens_per_second": null,
      "peak_vram_gib": 5.6,
      "peak_ram_gib": 7.6,
      "verify": "passed",
      "artifact": "D:\\inferyard\\results\\multi-node-20261202\\..."
    }
  ],
  "blocked": [],
  "notes": []
}
```

### multi-node-report.json

```json
{
  "schema_version": 1,
  "run_id": "multi-node-20261202",
  "version": "0.0.31",
  "generated_at": "2026-12-02T00:00:00Z",
  "nodes": [{ "node": "San3an-win", "platform": "windows", "summary": "..." }],
  "trials": [],
  "blocked": [],
  "rankings": { "zh-core:off": [] }
}
```

## 失败与边界

- 节点离线 / 网关 502 / 模型缺失：用新 `operationId` 重试一次；仍失败则标记阻塞，继续其他端。
- 部分结果保留，不覆盖原始证据；不静默跳过 `verify`。
- 不自动重启模型服务，不越过 HostLock/身份校验。
- 不把本机当测试节点，不让远端与本机共用 Studio Hub 端口/锁文件。

## 参考

- `references/run-spec.example.json`
- `references/node-payloads.md`
- `references/node-matrices.md`
- `cli/docs/installation.md`（真实 CLI 流程）

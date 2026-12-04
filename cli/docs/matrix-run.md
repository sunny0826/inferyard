# 多组矩阵无人值守测评（`matrix run`）

需要在一台机器上按「引擎 × 模型 × 上下文 × 启动参数变体」批量测评时，写一份 `matrix_plan` JSON（`inferyard --schema matrix_plan` 查看契约），由 CLI 逐组完成起服务、绑定、测评、核验与停服：

```json
{
  "schema_version": 3,
  "run_id": "win-20261202",
  "node": "San3an-win",
  "expected_version": "0.0.31",
  "suite": "zh-core",
  "reasoning_mode": "off",
  "smoke": {"suite": "zh-smoke", "min_pass_rate": 0.5},
  "preflight": {"min_available_ram_gib": 8.5, "min_free_vram_gib": 7.0, "forbid_processes": ["llama-server"]},
  "groups": [{
    "id": "W-1",
    "engines": [{"name": "llama.cpp (PrismML Fork, CUDA 12.4)", "path": "D:/inferyard/engines/prism-cuda-12.4", "family": "llama-cpp"}],
    "models": [{"name": "Qwen3-8B-Q4_K_M", "path": "D:/inferyard/models/Qwen3-8B-Q4_K_M.gguf"}],
    "context_sizes": [8192, 16384],
    "variants": [
      {"label": "f16", "args": ["-fa", "on"]},
      {"label": "q8", "args": ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"]}
    ],
    "min_speed_tps": 25
  }]
}
```

```bash
inferyard matrix run --plan matrix.json --out bench-matrix/win-20261202
```

- 每组试验（trial）前检查主机测评锁、残留进程与可用内存/显存门槛（组内 `preflight` 覆盖全局值）；不达标即整体停止，退出码 `2`。
- 配置 `smoke` 时，每个「引擎 × 模型」组合先跑快速检查题集（`zh-smoke`），通过率低于门槛则该组合的正式试验记为 `smoke_blocked`。
- `engines[].path` 支持 `installation.json`、引擎目录、`llama-server` 可执行文件或 `runtime-receipt.json`；变体参数不得覆盖模型、监听地址、端口与上下文长度。
- 产物：`<out>/report/studio.json`（逐次运行原始证据核验后生成）、`<out>/matrix-summary.json`（`matrix_summary` 契约，缺测保持 `null`）。退出码 `0` 全部完成，`3` 有试验失败或被快速检查拦截。
- 中断后用同一 `--plan` 与 `--out` 重跑即续测：已结束的试验不重跑，被中断的试验在新 `attempt-N` 目录重跑；计划内容变化会被拒绝。
- 同一 `--out` 同时只允许一个 `matrix run`；重复启动返回 `matrix_already_running`（退出码 `2`）。

## 通过 MCP 驱动（`inferyard mcp`）

`inferyard mcp` 在 stdio 上提供本地 MCP 服务，便于 agent 自行发现并调用矩阵工具，无需额外依赖：

| 工具 | 作用 |
| --- | --- |
| `schema` | 返回 `matrix_plan` / `matrix_summary` 的 JSON Schema |
| `matrix_validate` | 校验计划（`plan` 对象或 `plan_path`），列出 trial，不触碰任何服务 |
| `matrix_start` | 在后台启动 `matrix run` 并立即返回；确认本次子进程已取得目录锁才返回成功，提前退出时直接返回阻断原因，20 秒内未确认返回 `matrix_start_unconfirmed`。用同一 `plan_path` 与 `out` 再次调用即续跑 |
| `matrix_status` | `outcome`（`running` / `complete` / `partial` / `blocked`，异常终止且无结果时为 `stopped_without_result`）、trial 进度、最近一次启动的结果与本目录 `matrix-summary.json`、`<out>/matrix.log` 末尾 |

后台运行独立于 MCP 进程，MCP 客户端退出不会中断测评。在 MCP 客户端中注册：

```json
{"mcpServers": {"inferyard": {"command": "inferyard", "args": ["mcp"]}}}
```

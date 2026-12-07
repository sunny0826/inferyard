# Node Matrices (Quick Reference)

## 门禁阈值

| 节点 | 平台 | 门禁 |
| --- | --- | --- |
| `<win-node>` | Windows | 空闲显存 ≥ 7.0 GiB；空闲 RAM ≥ 8.5 GiB；HostLock `dirty=false` |
| `<mac-node>` | macOS | M-A 可用内存 ≥ 48.0 GiB；M-B ≥ 56.0 GiB；HostLock `dirty=false` |
| `<linux-node>` | Linux | 空闲 RAM ≥ 32.0 GiB；HostLock `dirty=false` |

## 批测矩阵

| 节点 | 分轨 | 引擎 | 模型 | 关键参数 | 速度下限 |
| --- | --- | --- | --- | --- | --- |
| Windows | W-1 | Prism CUDA 12.4 / 上游 llama.cpp CUDA 12.4 / PolyStrata CUDA 13.0 | Qwen3-8B-Q4_K_M、Qwen3.5-9B-UD-Q4_K_XL、LFM2-8B-A1B-UD-Q4_K_XL | 8K · FA=on · KV=q8_0；R2 8K/16K/32K × KV f16/q8_0/q4_0 | 25 tok/s |
| Windows | W-2 | Prism CUDA 12.4（-ngl auto） | Qwen3-14B-Q4_K_M 或 Ling-mini-2.0-16B | 4K · FA=on · KV=q8_0；总占用 ~11 GiB | 12 tok/s |
| macOS | M-A | mlx-lm 0.32.2 / vllm-metal 0.31.0 / Prism Metal | Llama-3.3-70B-4bit、DeepSeek-R1-Distill-70B-4bit、Qwen3.6-35B-A3B-8bit、Qwen3-32B-8bit | 8K · Promote K=2；R2 16K/32K/64K × KV f16/q8_0 | 6 tok/s |
| macOS | M-B | mlx-lm / Prism Metal / PolyStrata v0.2.20-poly.6 | Qwen3-Next-80B-A3B-4bit、GLM-4.5-Air-3bit、Qwen3.5-122B-A10B-UD-IQ3_XXS、Qwen3.8-Flash-Next | `iogpu.wired_limit_mb=57344`；测后恢复 0 | — |
| Linux | L-1 | Prism CUDA 12.8 | Qwen3-1.7B-Q4_K_M | 4K/8K · FA=on · KV=q8_0 | ~30 tok/s 预期 |
| Linux | L-2 | Prism CUDA 12.8（-ngl auto）/ Prism CPU | LFM2-8B-A1B-Q4_K_M、gemma-4-26b-a4b-it-Q4_K_M、Qwen3.6-35B-A3B-UD-Q4_K_XL、Qwen3.6-35B-A3B-Q5_K_M 或 GLM-4.7-Flash-Q4_K_M | 4K · Promote K=2；R2 FA=on × KV f16/q8_0 | 8 tok/s |

## 统一口径

- 题集：`zh-smoke`(24) 作为计划里的 `smoke` 门禁，`zh-core`(120) 作为 `suite`；默认 `reasoning_mode=off`。
- 门禁写进计划的 `preflight`（全局值，组内可覆盖），例如 M-A / M-B 分成两个组，分别设 48 / 56 GiB。
- 「速度下限」对应组内的 `min_speed_tps`，只标记 `below_speed_floor`，不中断批测。
- 「Promote K=2 / Round 2」由协调者按第 1 轮 summary 生成新计划，见 SKILL.md。
- `-ngl auto`、`--no-mmap`、FA、KV 都写进 `variants[].args`。
- verify 和 `studio.json` 由 `matrix run` 自动完成；速度口径以每个 trial 的 `speed_metric` 为准。

## 平台避坑

- 通用：新装引擎统一走 `inferyard engine prepare`（二进制，写 `.inferyard-managed-engine.json`）、`inferyard engine prepare-venv`（`mlx-lm` / `vllm`，写 `.inferyard-managed-engine.json`）或 `inferyard engine prepare-polystrata`（写 `.inferyard-runtime.json` 与 `installation.json`）；装完用 `inferyard assets scan --engine-root ... --include-engine-meta` 核验纳管状态。
- Windows：覆盖安装前停 `inferyard.exe` / `llama-server.exe`（文件锁）；16 GB RAM 用 `--no-mmap`。
- macOS：M-B 改过 `iogpu.wired_limit_mb` 必须恢复 `0`；Studio 48 GiB 上限是 UI 门禁，破壁走 CLI。
- Linux：模型走 `--source modelscope` + 固定 commit；`--resume` 续传；跑完 `inferyard assets scan`。

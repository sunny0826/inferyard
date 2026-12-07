# Windows 8GB 独立显卡笔记本本地推理测评报告

- **测试硬件**：Intel Core i9-12900HX · NVIDIA GeForce RTX 4060 Laptop（8 GB 专用显存）· 16 GB DDR5 系统内存
- **测试基准**：InferYard `0.0.43` · `zh-core-v3`（120 题，2026-12-07 批测，思考模式关闭 `reasoning_mode=off`）
- **术语标准**：参见 [InferYard 中英对照术语表](glossary.md)

> [!IMPORTANT]
> **核心结论**：在 8 GB 专用显存 + 16 GB 系统内存的 Windows 笔记本上（统一以 `zh-core-v3` 120 题为准）：
> 1. **8K 日常主力**：`Qwen3-8B-Q4_K_M`（官方 `llama.cpp b10743 CUDA`，`-ngl 99 -fa on -ctk q8_0 -ctv q8_0 --no-mmap`）取得 **`67/120 (55.8%)`**、解码速度 **`49.05 tok/s`**、进程内存 **`2.98 GiB`**。
> 2. **高频高速生成 (`MoE`)**：`LFM2-8B-A1B-UD-Q4_K_XL`（同参数 `-ngl 99`）解码速度达 **`190.29 tok/s`**（输出吞吐 `132.76 tok/s`，进程内存 `0.95 GiB`），`zh-core-v3` 得分 **`47/120 (39.2%)`**。
> 3. **14B CPU+GPU 混合运行**：`Qwen3-14B-Q4_K_M`（`4K`，`-ngl auto`）取得本批最高得分 **`74/120 (61.7%)`**（六类分项与 macOS 实测完全一致），但解码速度降至 **`8.34 tok/s`**，仅适合对延迟不敏感的离线批处理。

---

## 一、`zh-core-v3` 实测结果

固定思考模式关闭（`reasoning_mode=off`），基于官方 `llama.cpp b10743 CUDA`（`-fa on -ctk q8_0 -ctv q8_0 --no-mmap`）：

| 模型 | 推理引擎与参数 | 上下文长度 | `zh-core-v3` 得分 | 六类分项得分 *(指令/提取/问答/数学/分类/结构化)* | 解码速度 (`tok/s`) | 输出吞吐 (`tok/s`) | 进程内存 |
| :--- | :--- | :---: | :---: | :---: | :---: | :---: | :---: |
| **`Qwen3-14B-Q4_K_M`** *(CPU+GPU 混合)* | 官方 `llama.cpp` (`-ngl auto`) | `4K` | **74/120** (61.7%) | `12/14/15/3/17/13` | `8.34` | `7.14` | `5.95 GiB` |
| **`Qwen3-8B-Q4_K_M`** *(CUDA `-ngl 99`)* | 官方 `llama.cpp` (`-ngl 99`) | `8K` | **67/120** (55.8%) | `12/14/13/0/17/11` | **`49.05`** | `42.11` | `2.98 GiB` |
| **`LFM2-8B-A1B-UD-Q4_K_XL`** *(`MoE`, CUDA `-ngl 99`)* | 官方 `llama.cpp` (`-ngl 99`) | `8K` | **47/120** (39.2%) | `7/10/11/0/11/8` | **`190.29`** | `132.76` | `0.95 GiB` |

---

## 二、阻塞与待补测说明

- **内存安全门槛中止**：`Qwen3.5-9B-UD-Q4_K_XL` 与 `Qwen3.5-4B-Q4_K_M` 在 16 GB 系统内存桌面负载下运行途中触发 `1.0 GiB` 可用内存安全门槛（`memory_safety_budget_reached`）中止，需清理桌面后台内存后补测。
- **工具链问题记录**：
  - `NInfer 0.19.1`（`Qwen3.5-4B-MTP`）在 `0.0.43` `matrix` 链路触发 `unsupported_platform`；
  - `PolyStrata CUDA`（`LFM2-8B-A1B`）模型就绪后因 Windows `.venv` 启动器子进程监听触发 `local_engine_listener_mismatch`（已在本分支修复）；
  - `0.0.43` 在受限 `PATH` 下探测 `nvidia-smi` 失败导致 `studio.json` 元数据误记 `backend=cpu`，实际启动参数为 `-ngl 99` 且解码速度达 `49.05` / `190.29 tok/s`（同机 CPU 对照为 `31.54 tok/s`），已在 `device_gpu.py` 与 `candidate.py` 修复。
- **目录证据同步**：`model-qwen3-8b-q4km` 与 `model-lfm2-8b-a1b-ud-q4kxl` 的 `zh-core-v3` CUDA 实测证据已写入 `models/evidence/*.json`；未完成 `zh-core-v3` 实测的模型不保留旧版得分，在目录中保持待测状态。同期 macOS 实测参见 [macOS 64GB 统一内存本地推理测评报告](macos-batch-report.md)。

# Node Dispatch Payloads

派发时把对应节点段落替换占位符，作为一条自包含消息发送。节点应**自门禁**：preflight 或 smoke 不达标就停止并回报，不进入正式批测，减少往返跳数。

## 公共头（三端都带）

```text
【多端批测派发】run_id=<RUN_ID> · <NODE> · <PLATFORM>
版本：inferyard <VERSION>（必须与本机一致）
题集：先 <SMOKE_SUITE>(40) 门禁，再 <SUITE>(120) 正式；reasoning_mode=<off|on>
隔离目录：workspace=<WORKSPACE>；results=<OUTPUT_ROOT>；reports=<REPORT_ROOT>
约束：不覆盖全局安装；不自动重启模型服务；不越过 HostLock；结束后清理残留进程。

请按顺序执行并回报：
1) preflight：inferyard --version、HostLock dirty、空闲内存/显存、残留推理进程
2) 新模型/新引擎先跑 <SMOKE_SUITE>(40)；不通过立即停止并回报
3) 通过后按矩阵跑 <SUITE>(120)；每组 inferyard verify --path <run_dir>，失败立即停止并回报
4) 全部完成：inferyard report --runs <run_dir...> --out <REPORT_ROOT>/studio.json
5) 回传 node_summary.json（按 SKILL.md 契约）+ studio.json 路径（或 lody_upload 附件）
6) 收尾：停止服务，确认 HostLock dirty=false、无残留进程

回报格式：先给一段简短进度（preflight/smoke/formal 各一行），再给 node_summary.json。
```

## Windows：San3an-win

```text
本端 profile：W-1 + W-2（RTX 4060 Laptop 8 GB + 16 GB RAM）
门禁：空闲显存 ≥ 7.0 GiB，空闲物理内存 ≥ 8.5 GiB；HostLock dirty=false。

W-1（8 GB 纯显存 + 32K 窗口）：
- 引擎：Prism CUDA 12.4、上游 llama.cpp CUDA 12.4、PolyStrata CUDA 13.0
- 模型：Qwen3-8B-Q4_K_M、Qwen3.5-9B-UD-Q4_K_XL、LFM2-8B-A1B-UD-Q4_K_XL
- Round 1：Context=8192、FA=on、KV=q8_0；速度下限 25 tok/s；Promote K=2
- Round 2：Context=[8192,16384,32768] × FA=on × KV=[f16,q8_0,q4_0]
- PolyStrata 不支持的架构（如 qwen3/qwen35）跳过并记录

W-2（8G 显存 + 8G 空闲内存轻度混推）：
- 引擎：Prism CUDA 12.4（-ngl auto）
- 模型：Qwen3-14B-Q4_K_M 或 Ling-mini-2.0-16B
- Context=4096、FA=on、KV=q8_0；速度下限 12 tok/s；总占用控制在 ~11 GiB

注意：16 GB RAM 下统一 --no-mmap 并关闭主机端提示缓存；Windows 文件锁需先停 inferyard.exe / llama-server.exe。
```

## macOS：64G

```text
本端 profile：M-A + M-B（Apple M5 Pro 64 GB 统一内存）
门禁：M-A 系统可用内存 ≥ 48.0 GiB；M-B ≥ 56.0 GiB；HostLock dirty=false。

M-A（Studio 48 GiB 压线档）：
- 引擎：mlx-lm 0.32.2（mlx 0.32.5）、vllm-metal 0.31.0、Prism Metal
- 模型：Llama-3.3-70B-Instruct-4bit、DeepSeek-R1-Distill-Llama-70B-4bit、
  Qwen3.6-35B-A3B-8bit、Qwen3-32B-8bit 或 gemma-4-31b-it-8bit
- Round 1：Context=8192、Promote K=2、速度下限 6 tok/s
- Round 2：Context=[16384,32768,65536] × FA=on × KV=[f16,q8_0]

M-B（CLI 56 GiB 破壁档）：
- 先 sudo sysctl iogpu.wired_limit_mb=57344（不得超过 57344，保留 ≥8 GiB 给系统）
- 模型：Qwen3-Next-80B-A3B-Instruct-4bit、GLM-4.5-Air-3bit、
  Qwen3.5-122B-A10B-UD-IQ3_XXS × Prism Metal、PolyStrata × Qwen3.8-Flash-Next
- 测后必须 sudo sysctl iogpu.wired_limit_mb=0 恢复
```

## Linux：omarchy

```text
本端 profile：L-1 + L-2（GeForce MX550 2 GB + 38 GB RAM）
门禁：空闲物理内存 ≥ 32.0 GiB；HostLock dirty=false；inferyard 与 llama-server 同用户运行。

L-1（2 GB 纯显存独立加速基线）：
- Prism CUDA 12.8 × Qwen3-1.7B-Q4_K_M
- Context=4096/8192、FA=on、KV=q8_0；验证新版 CLI 真实解码速度采集（预期 ~30 tok/s）

L-2（2 GB 显存驻 Attention + 28.5 GiB 内存预算池）：
- 引擎：Prism CUDA 12.8（-ngl auto）、Prism CPU（省内存对照）
- 模型梯度：LFM2-8B-A1B-Q4_K_M → gemma-4-26b-a4b-it-Q4_K_M →
  Qwen3.6-35B-A3B-UD-Q4_K_XL → Qwen3.6-35B-A3B-Q5_K_M 或 GLM-4.7-Flash-Q4_K_M
- Context=4096、Promote K=2、速度下限 8 tok/s；Round 2 FA=on × KV=[f16,q8_0]

注意：模型统一走 --source modelscope + 固定 commit；下载用 --resume；跑完 inferyard assets scan。
```

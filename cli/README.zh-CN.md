# InferYard CLI

[English](README.md) | 中文

`inferyard` 是 [InferYard Studio](../README.zh-CN.md) 的命令行执行子项目。Studio
提供桌面界面并管理模型服务，通过调用 `inferyard` 执行冻结测评题集、保存答案与请求耗时/资源原始证据，
并生成供 Studio 展示的 `studio.json` 报告。质量、请求耗时和内存分别展示；比较条件不足时说明原因，
不合成一个总分。

## 安装

需要 Python 3.15（由 `uv` 自动受管安装）以及 `uv >= 0.13.6`：

```bash
uv tool install --managed-python --python 3.15 inferyard
inferyard --versions
inferyard --help
```

升级已有安装：

```bash
uv tool upgrade inferyard
```

## 常用命令速查

| 命令 | 用途 |
| --- | --- |
| `inferyard init --out DIR` | 初始化工作区并导出测评题集（默认导出 `benchmarks/catalog.json` 中的默认测评题集，也可重复传 `--bundle <名称\|本地JSON路径>`） |
| `inferyard bundles list\|verify` | 列出 `benchmarks/` 已注册测评题集，或校验内置/本地自定义测评题集 JSON |
| `inferyard catalog list\|recommend\|verify\|refresh\|pending\|plan-matrix\|import-evidence\|add` | 浏览、校验与维护统一模型目录 `models/catalog.json`（`catalog add` 自动探测 ModelScope 镜像并支持 `--mirror-source` / `--no-mirror-probe`），执行 5 级硬件适配推荐、生成待测矩阵计划并导入实测证据 |
| `inferyard device-check --json` | 只读设备预检并输出基于实测数据的硬件感知首装推荐（`mlx-lm`、`vllm-metal`、`llama.cpp`、`NInfer`、`PolyStrata`） |
| `inferyard engine prepare-polystrata` | 自动准备本地 PolyStrata（支持 `--engine-only --prebuilt-source` 仅安装纯引擎运行时，或完整引导安装） |
| `inferyard engine prepare-strata` | 安装官方 Strata Terminal 与 q4_lite 引擎组件（校验 SHA-256 与签名 feed，生成 `installation.json`，不下载模型） |
| `inferyard engine prepare` / `engine prepare-venv` / `engine check` | 下载校验并解包受管二进制引擎，或创建/升级受管 Python 虚拟环境引擎（`mlx-lm` / `vLLM`，自动写入 `.inferyard-managed-engine.json`），或只读核验本机引擎与 `installation.json` |
| `inferyard engine detect` / `engine init-installation` | 探测本机引擎二进制或 Python 虚拟环境，并生成通过校验的 `installation.json` |
| `inferyard model acquire` / `model resolve` / `model acquire-polystrata` | 解析或下载固定版本的 Hugging Face / ModelScope 模型（GGUF、`.ninfer`、目录模型），或基于已装 PolyStrata 引擎独立获取 PolyStrata 模型包（`--output jsonl`） |
| `inferyard assets scan` | 只读扫描本地模型与引擎目录（同时发现二进制与自包含 `installation.json` 引擎，支持 `--include-engine-meta`） |
| `inferyard serve prepare` | 生成回环 `serve-plan.json`（`serve_plan` schema），无需创建测评任务即可启动本地 OpenAI 兼容模型服务（`--model`、`--installation \| --engine \| --runtime-receipt`、`--context-size`、`--port`、`--out`、`--json`） |
| `inferyard service discover` | 只读发现本机回环地址上正在运行的推理服务（`/health`、`/v1/models`） |
| `inferyard join <CODE>` | 使用一次性 6 位配对码通过同局域网免 IP 广播自动发现并配对接入 InferYard Studio mTLS 1.3 Hub（亦支持可选 `--hub`、`--ca-sha256`、`--code`、`--state-dir`、`--no-autostart`、`--source-hint`） |
| `inferyard agent run\|install-autostart\|uninstall-autostart` | 运行常驻 stdlib `ssl` mTLS 1.3 节点代理（控制流 RPC、协作式 `cancel.json` 远端测评、崩溃不自动重启服务监管与按需回环隧道）或安装/卸载用户态静默自启；代理可按 Studio 请求升级自身的 uv tool 安装并原地重启 |
| `inferyard plan` | 预览（`--dry-run`）或冻结离线实验计划（支持 `--preset context-speed` 用于长上下文速度测试） |
| `inferyard matrix run` | 按 `matrix_plan` JSON 在本机无人值守执行 引擎 × 模型 × 上下文长度 × 参数变体 矩阵（`--plan`、`--out`）：逐组主机预检、可选快速检查、自动起停服务、生成已核验的 `studio.json` 与 `matrix-summary.json`；使用同一 `--out` 重跑即可续测 |
| `inferyard mcp` | 通过 MCP（stdio）向本机 agent 提供矩阵工具（`schema`、`matrix_validate`、`matrix_start`、`matrix_status`）；`matrix_start` 在后台运行，客户端退出不影响测评 |
| `inferyard worker --stdio` | 运行基于 stdio 的常驻预热 CLI 工作进程（供 Studio `WorkerPool` 复用）或自动过期的本机私有 Unix 套接字热守护进程（`--daemon-sock`） |
| `inferyard probe` / `run` / `resume` | 探测已绑定服务、执行单次/计划测评，或续测未执行用例 |
| `inferyard verify` / `report` / `speed-results` | 离线核验封存的运行目录、合并生成 `studio.json` 报告，或读取已核验的长上下文速度批次结果 |
| `inferyard compare` / `compare-engines` | 离线对比冻结测评证据或跨引擎对比批次 |
| `inferyard --schema <kind>` / `--versions` | 导出活动 JSON Schema（`schema_version = 3`）或运行时与依赖版本信息 |

## 从终端开始

1. 安装 `inferyard`，初始化工作区（`inferyard init --out DIR`）并运行设备预检（`inferyard device-check --json`）。
2. 按目标平台创建测评配置，在独立终端按配置参数启动模型服务，并用实际 PID 和本机端点绑定。
3. 默认运行 `zh-core`（可选附加 `zh-svg-pelican`），核验原始运行目录并生成 `studio.json` 报告。已有完整 `zh-core` 结果时，可按需补跑 `zh-svg-pelican`。
4. 在 Studio 阅读 `studio.json`。交付时一并复制封存的运行目录和报告（如需脱敏公开证据可使用 `inferyard public package`）。

桌面工作流从 [Studio 总览页](../studio/README.md#pages-and-first-launch) 开始。Studio 会自动准备本机运行环境（或复用并随更新自动升级已有 CLI），并管理自己启动的服务。

## 继续阅读

[InferYard Studio](../README.zh-CN.md) · [Studio 说明](../studio/README.md) ·
[测评题集说明](../benchmarks/README.md) ·
[贡献指南](CONTRIBUTING.md) · [变更记录](CHANGELOG.md)

CLI 开发命令在本仓库的 `cli/` 目录内执行；根级 `mise` tasks 已内置切换目录。项目采用 [MIT 许可证](LICENSE)。

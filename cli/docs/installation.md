# 使用 uv 安装与准备测评

项目采用 [MIT 许可证](../LICENSE)。以下每条命令也可用 `uvx --isolated --managed-python --python 3.15 inferyard ...` 单次运行；详细参数通过 `inferyard --help` 查询。

## 1. 安装与升级 uv 与 CLI

从 [uv 官方安装页](https://docs.astral.sh/uv/getting-started/installation/)安装 `uv`（要求 `uv >= 0.13.6`），随后安装 `inferyard`（由 `uv` 自动受管安装 Python 3.15）：

```bash
uv tool install --managed-python --python 3.15 inferyard
inferyard --versions
inferyard --help
```

升级到最新版本：

```bash
uv tool upgrade inferyard
```

若使用 GitHub Releases 离线附件，在核对 `SHA256SUMS` 后直接安装 wheel：

```bash
uv tool install --managed-python --python 3.15 ./inferyard-*.whl
```

在已缓存相同解释器与依赖的环境可附加 `--offline` 运行。

## 2. 初始化工作区、设备检查与资产准备

```bash
inferyard init --out bench-ops
inferyard device-check --model /path/to/model.gguf --out bench-ops/preflight/device-1 --json
```

- 省略 `--bundle` 时导出默认测评题集 `zh-core` 与 `zh-svg-pelican`；显式传入 `--bundle` 可选 `zh-smoke`、`zh-core`、`zh-svg-pelican` 或 `zh-context-speed`。
- `inferyard init --out` 接受不存在的新目录、已存在的非符号链接空目录，或仅含非符号链接受管子目录（`models`、`engines`、`results`、`reports`）的目录，不覆盖历史产物。
- 工作区当前阶段可随时用 `inferyard progress --workspace bench-ops` 查询（若结果或报告目录位于工作区外，可附加 `--results DIR` / `--reports DIR`）；已有本地资产可通过 `inferyard assets scan` 只读扫描（同时发现二进制引擎与工作区 `engines/` 内自包含的 `installation.json` 受管引擎，可附加 `--include-engine-meta` 输出规范化的 `family`、`version`、`distribution` 与 `managed` 元数据），正在运行的本机推理服务可通过 `inferyard service discover` 只读发现。
- `inferyard device-check --json` 同时输出基于实测数据的硬件感知首装推荐（`starter_recommendation`）：按 Apple Silicon、NVIDIA CUDA、AMD ROCm（`hip`）与 CPU / CPU+GPU 混合运行档位综合匹配 `mlx-lm`、`vllm-metal`、`llama.cpp`、`NInfer` 与 `PolyStrata`（Apple Silicon 默认优先推荐 `mlx-lm`）。

### 模型解析与下载（`model resolve` / `model acquire`）

支持从 Hugging Face 与 ModelScope 解析并下载单文件 GGUF、多分片 GGUF、`.ninfer` 容器或完整目录模型（`--kind auto|gguf|ninfer|directory`）：

```bash
# 先解析到不可变 revision 与文件清单
inferyard model resolve --source <HF_OR_MODELSCOPE_URL> --kind auto

# 下载到新目录（支持断点续传、独立代理与流式 JSON 进度）
inferyard model acquire \
  --source <HF_OR_MODELSCOPE_URL> \
  --kind auto \
  --out bench-ops/models/my-model \
  --resume \
  --progress-stream \
  --proxy-origin http://127.0.0.1:7890
```

如需私有仓库认证，通过 `--token-env ENV_VAR_NAME` 仅传入环境变量名。下载固定版本引擎压缩包可使用 `inferyard engine acquire` / `inferyard engine prepare`（同样支持 `--proxy-origin`、`--resume`、`--progress-stream`）。其中 `inferyard engine prepare` 支持重复传入 `--runtime-source`（及按顺序一一对应的 `--runtime-expected-sha256`）将多份运行时压缩包中的共享库提取至引擎同级目录，并自动写入 `.inferyard-managed-engine.json` 受管凭证（可供 Studio 与远端代理服务直接受管与卸载）；针对固定版本 Linux `llama.cpp`（PrismML 分支）CUDA 12.8 压缩包，省略 `--runtime-source` 时会自动绑定固定版本与 SHA256 的 `cudart` + `cuBLAS` 运行时包（Windows `--profile` 模式仍仅接受单份运行时压缩包）。未显式传入 `--proxy-origin` 时会自动识别环境变量或 Windows 系统代理，并在服务端支持字节范围请求时自动启用 `Range` 并发分片下载。

### 自动准备受管 Python 引擎虚拟环境（`engine prepare-venv`）

安装或原地升级受管的 `mlx-lm` / `vLLM` 虚拟环境引擎时，统一使用 `inferyard engine prepare-venv`（自动创建 `venv/`、生成校验通过的 `installation.json`，并写入 `.inferyard-managed-engine.json` 供 Studio 自动受管）：

```bash
# 新建受管 mlx-lm 引擎
inferyard engine prepare-venv \
  --family mlx-lm \
  --package mlx-lm==0.32.2 \
  --out bench-ops/engines/mlx-lm-0.32.2 \
  --progress-stream

# 原地升级已有受管虚拟环境引擎
inferyard engine prepare-venv \
  --family mlx-lm \
  --package mlx-lm \
  --out bench-ops/engines/mlx-lm-0.32.2 \
  --upgrade
```

也支持重复传入 `--wheel-url`（例如 macOS `vllm-metal` wheel）、`--python`（默认 `3.12`）、`--version`、`--proxy-origin` 与 `--progress-stream`。

### 自动准备本地 PolyStrata（推荐）

在受支持的 macOS（Apple Silicon）、Linux x64 或 Windows x64 设备上，可直接通过一条命令自动完成预检、独立 Python 3.10–3.13 虚拟环境与运行时构建、模型下载并生成 `installation.json`：

```bash
inferyard engine prepare-polystrata \
  --out bench-ops/engines/polystrata \
  --data-dir bench-ops/polystrata-data \
  --progress-stream
```

常用选项：
- `--engine-only --prebuilt-source <URL|PATH>`（可选 `--prebuilt-expected-sha256`）：仅安装/升级 PolyStrata 运行时源码、独立 `.venv` 依赖与预编译 `strata-poly` 二进制，不下载模型、不要求本机编译链；可直接运行兼容 GGUF 模型
- `--family` / `--model`（如 `--family qwen36 --model UD-Q4_K_M`）、`--context`
- `--backend auto|cuda|hip|metal`、`--model-source auto|modelscope|huggingface`、`--gguf-path`（复用本地 GGUF）
- `--python /path/to/python3.12`（显式指定用于创建 PolyStrata 独立 `.venv` 的 Python 3.10–3.13 解释器，独立于 CLI 自身的 Python 3.15 环境）
- `--proxy-origin http://127.0.0.1:7890`、`--resume`（断点续装）、`--progress-stream`（向 stderr 输出单行 JSON 进度事件）

如需在已安装的 PolyStrata 引擎上独立获取 PolyStrata 模型包（如 Qwen3.8 `Q2_0`，通过上游 `--output jsonl` 结构化输出并将 `strata-*.json` 统一落盘至共享 `--data-dir`）：

```bash
inferyard model acquire-polystrata \
  --installation bench-ops/engines/polystrata/installation.json \
  --family qwen \
  --model Q2_0 \
  --progress-stream
```

安装完成后可使用 `inferyard engine check --installation bench-ops/engines/polystrata/installation.json` 核验。

## 3. 创建测评配置

### 跨平台本地引擎配置文件（`installation.json`）

在 macOS、Linux 或 Windows 上接入独立安装的 `polystrata`、`llama-cpp`、`mlx-lm`、`vllm`、`ninfer` 或 `lmstudio` 时，可先探测本机可执行文件与虚拟环境，再生成并校验 `installation.json`（完整 Schema 见 `inferyard --schema local_engine_installation`）：

```bash
# 只读探测本机引擎二进制与 Python 虚拟环境
inferyard engine detect --extra-path /abs/path/to/venv

# 生成并自动校验 local-engine-installation.v1 配置文件
inferyard engine init-installation \
  --family mlx-lm \
  --executable /abs/path/to/venv/bin/python3 \
  --working-directory /abs/path/to/workdir \
  --runtime-root /abs/path/to/venv \
  --out bench-ops/engines/mlx-lm/installation.json
```

CLI 将 `Niko1221/Strata` 登记为独立的 `strata` 家族，`simplexai-labs/PolyStrata` 保持为 `polystrata`；初始化 Strata 安装时使用 `--family strata`，两者共享 OpenAI 兼容测评与进程绑定实现，但下载源与资产归类互不复用。

Strata 的托管安装使用 `inferyard engine prepare-strata --out <dir>`：CLI 下载官方 Terminal 包并校验 SHA-256，解压到 `<dir>/terminal/<version>`，用 `strata update --check` 核验签名 feed，再调用 Terminal 自带的 `shape_engine.ensure`（setup 与 `strata launch` 使用的同一入口）按本机显卡从该签名 feed 安装 Qwen4 配置引用的 `q4_lite` 引擎组件，最后写入 `installation.json`。`--skip-engine` 可只装 Terminal；自定义 `--terminal` 远程包必须同时提供 `--expected-sha256`。

Strata v0.2.26 的独立安装可直接将 `terminal/<version>/python/bin/python3` 传给 `--executable`；`working_directory` 与 `terminal/<version>`、`components/shapes/q4_lite/engine/<version-platform>` 运行时目录会自动识别。Qwen4-35B-A3B 的 `--model` 应传上游 setup/launch 生成的 `strata-qwen4-35b-a3b-*.json`，不要直接传原始 `.strata` 或未经 prepared 配置的 GGUF；配置派生会保留 Effort、Loop、MTP 及其资产路径。未显式传 `--reasoning-mode` 时继承配置中的 Effort；显式 `on/off` 分别映射为 `high/none`，Qwen4 不接受与规范 `model_name` 不同的 `--served-model` 别名。

生成的 `installation.json` 示例（支持标准 `venv`、`uv`、`conda` 环境及自定义非敏感环境变量，如 `HF_ENDPOINT`、`CUDA_VISIBLE_DEVICES`）：

```json
{
  "schema_version": 3,
  "definition": "local-engine-installation.v1",
  "family": "mlx-lm",
  "executable": "/abs/path/to/venv/bin/python3",
  "working_directory": "/abs/path/to/workdir",
  "runtime_roots": ["/abs/path/to/venv"],
  "environment": {}
}
```

可通过 `inferyard engine check --installation /abs/path/to/installation.json` 核验，并通过 `--installation`（或 `--engine` / `--runtime-receipt`）配合 `--model` 与 `--results` 直接创建测评配置（不计算模型权重哈希；支持重复传入成对的 `--bundle` 与 `--out` 一次批量生成多个题集配置）：

```bash
inferyard config create \
  --installation bench-ops/engines/mlx-lm/installation.json \
  --model /abs/path/to/model \
  --results bench-ops/results \
  --bundle bench-ops/bundles/zh-core.json \
  --out bench-ops/candidates/zh-core-1 \
  --bundle bench-ops/bundles/zh-svg-pelican.json \
  --out bench-ops/candidates/zh-svg-pelican-1
```

对于各类本地引擎（`PolyStrata`、`llama.cpp`、`mlx-lm`、`vLLM`、`LM Studio` 及 `llama.cpp`（PrismML 分支）），可通过 `--reasoning-mode {off,on}` 控制是否开启思考模式（开启时会自动上调默认输出 token 上限，PolyStrata 亦会保留模型配置中的思考预算参数）。

在 Studio 中，也可通过「模型库 → 引擎 → 添加本地引擎」直接探测、生成或导入已有 `installation.json` 完成关联。

### Windows x64：使用固定版本 `llama.cpp`（PrismML 分支）压缩包

除上述本地 PolyStrata 自动安装方式外，如使用 `llama.cpp`（PrismML 分支）固定版本 `prism-b10743-adfffbe` 压缩包，可校验解包后创建测评配置（CUDA 12.4 需额外传入 `--runtime-archive`）：

```powershell
# CPU
inferyard runtime prepare --profile prism-b10743-adfffbe-win-cpu-x64 `
  --archive 'C:\Downloads\llama-prism-b10743-adfffbe-bin-win-cpu-x64.zip' `
  --out 'bench-ops\assets\cpu-runtime'

# CUDA 12.4
inferyard runtime prepare --profile prism-b10743-adfffbe-win-cuda-12.4-x64 `
  --archive 'C:\Downloads\llama-prism-b10743-adfffbe-bin-win-cuda-12.4-x64.zip' `
  --runtime-archive 'C:\Downloads\cudart-llama-bin-win-cuda-12.4-x64.zip' `
  --out 'bench-ops\assets\cuda-runtime'

inferyard config create --preflight 'bench-ops\preflight\device-1\device-preflight.json' `
  --runtime-receipt 'bench-ops\assets\cuda-runtime\runtime-receipt.json' `
  --bundle 'bench-ops\bundles\zh-core.json' --results 'bench-work\results' `
  --out 'bench-ops\candidate'
```

Windows 另提供 `inferyard memory-check [--protect-pid PID] --out NEW_DIR` 只读诊断物理内存与工作集，以及基于 `configs/` 示例模板的 KVMem / NInfer 固定质量配置。

### macOS arm64

如从 GitHub Releases 下载 `.dmg` 安装 InferYard Studio，拖入 `Applications` 后首次启动前需清除隔离属性（当前安装包未签名）：

```bash
xattr -dr com.apple.quarantine /Applications/InferYard\ Studio.app
```

使用本地 `llama-server`（同目录保留 `libggml-metal.dylib` 等动态库）创建测评配置：

```bash
inferyard config create --workspace bench-ops --bundle zh-core --engine /path/to/llama-server --out bench-ops/candidates/zh-core-1
```

### Linux x64

除 `installation.json` 流程外，使用本地 `llama-server` 时可导出 GGUF 聊天模板与文件清单，填入 `bench-ops/configs/linux.example.toml` 副本：

```bash
inferyard config assets --model /path/to/model.gguf --engine /path/to/llama-server --out bench-ops/assets/local-model
```

## 4. 启动服务、绑定、运行与生成报告

在独立终端按测评配置中的 `engine.binary_path` 与完整 `engine.startup_args` 启动模型服务，随后连接真实 PID 与本机服务地址（凭据仅通过 `endpoint.api_key_env` 环境变量名引用）：

```bash
inferyard config bind --candidate bench-ops/candidates/zh-core-1/candidate.toml --pid 1234 --endpoint http://127.0.0.1:48857 --out bench-ops/bound/zh-core-1
inferyard run --config bench-ops/bound/zh-core-1/config.toml
inferyard verify --path bench-ops/results/CORE_RUN_ID
```

常规测评再按相同流程运行 `zh-svg-pelican`，最后合并生成报告供 Studio 打开（导出脱敏分享包可使用 `inferyard public package`）：

```bash
inferyard report --runs bench-ops/results/CORE_RUN_ID bench-ops/results/SVG_RUN_ID --out bench-ops/reports/summary-1
```

### 长上下文速度（`zh-context-speed`）

测量 64K / 128K / 256K 上下文长度下的预填充速度与解码速度时，先导出 `zh-context-speed` 工作区并运行设备检查，创建并连接对应上下文长度的测评配置，再生成测试计划、执行批次并读取结果：

```bash
# 1. 导出长上下文速度工作区并运行设备检查
inferyard init --bundle zh-context-speed --out bench-ops-ctx
inferyard device-check --model /path/to/model.gguf --out bench-ops-ctx/preflight/device-1 --json

# 2. 创建 64K 测评配置（128K 用 131072，256K 用 262144；Windows 使用 --runtime-receipt 替代 --engine），启动服务后执行 config bind
inferyard config create --profile context-speed --context-size 65536 \
  --workspace bench-ops-ctx --bundle zh-context-speed \
  --engine /path/to/llama-server \
  --out bench-ops-ctx/candidates/ctx-64k

# 3. 生成长上下文速度测试计划、执行并读取结果
inferyard plan --preset context-speed --config bench-ops-ctx/bound/ctx-64k/config.toml --out bench-ops-ctx/plans/ctx-64k
inferyard run --plan bench-ops-ctx/plans/ctx-64k/plan.json --output-root bench-ops-ctx/results/ctx-64k-batch
inferyard speed-results --batch bench-ops-ctx/results/ctx-64k-batch
```

### 多组矩阵无人值守测评（`matrix run`）

按「引擎 × 模型 × 上下文 × 启动参数变体」在单机无人值守批量测评，见 [matrix-run.md](matrix-run.md)。

### 独立启动本地模型服务（无需测评任务）

仅需启动本地 OpenAI 兼容模型服务、不建测评任务时，使用 `inferyard serve prepare` 生成本机服务启动配置 `<out>/serve-plan.json`（不计算模型哈希、无需题集或设备检查，上下文长度可设为任意不超过模型上限的正整数）：

```bash
# 引擎来源三选一：--installation <dir|installation.json> / --engine <path> / --runtime-receipt <path>
inferyard serve prepare \
  --model /path/to/model.gguf \
  --engine /path/to/llama-server \
  --context-size 16384 \
  --port 48857 \
  --out ./serve-out \
  --json
```

该命令会写入 `<out>/serve-plan.json` 并准备引擎所需的配套文件，不会自动启动进程；保留输出目录，按配置中的 `working_directory`、`environment` 与 `argv` 另行启动服务。查询 `serve_plan` 格式定义：

```bash
inferyard --schema serve_plan
```

退出码约定：`0` 完成、`2` 输入或身份预检阻断、`3` 运行不完整、`4` IO 或工具错误、`130` 取消。

## 5. 接入远端机器（`join` / `agent`）

如需将另一台 Windows、Linux 或 macOS 机器接入本地 [InferYard Studio](../../studio/README.md) 进行远端本机测评（避免网络往返干扰计时）与本地端口映射，可在 Studio 左栏点击「添加新机器」复制一行短命令，或在远端普通用户终端手动配对：

```bash
# 使用一次性 6 位配对码与 Studio CA 公钥 SPKI SHA-256 指纹配对（支持重复 --hub 传入多候选地址）
inferyard join \
  --hub 100.84.1.2:48860 \
  --code 839-204 \
  --ca-sha256 <STUDIO_CA_SPKI_SHA256>

# 手动在前台运行常驻 mTLS 1.3 代理（可选 --hub 临时覆盖连接地址，如 SSH -R 反向端口）
inferyard agent run

# 单独安装或卸载用户态静默自启（Windows pythonw.exe / macOS LaunchAgent / Linux systemd --user 或守护脚本）
inferyard agent install-autostart
inferyard agent uninstall-autostart
```

- 凭据与客户端证书仅保存在用户受限状态目录（默认 `~/.inferyard/node`，可通过 `--state-dir` 或 `INFERYARD_NODE_STATE_DIR` 指定；POSIX 权限 `0700`/`0600`，Windows 为当前用户 SID 独占 ACL），无需引入额外 Python 加密依赖。
- 节点下载的引擎与模型默认位于状态目录下的 `workspace/`（Windows 上即 C 盘用户目录）。可在 Studio「机器配置」抽屉的「下载目录」中改到其他磁盘（如 `D:\InferYard`），新下载写入 `<目录>/engines` 与 `<目录>/models`；原有下载保留在原位置并继续可用、可删除。
- 远端测评流量全程走目标节点本机 `127.0.0.1` 地址并由节点进程锁保护；引擎异常退出后仅记录退出码与末尾日志，不会自动重启。
- 报告导出明确区分来源：由远端原始运行目录生成时标记 `verified_from_raw: true`（`raw_evidence`），直接导出既有 `studio.json` 时仅做 Schema 校验并标记 `verified_from_raw: false`（`schema_only`）。

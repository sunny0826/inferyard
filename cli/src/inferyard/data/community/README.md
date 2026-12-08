# InferYard 首次上手路线图

本工作区是 `{{WORKSPACE}}`。请使用本地已有的模型与引擎文件；如需获取请另行下载。
命令本身不会自动启动或停止模型服务。请保留原始运行产物，每次创建配置或生成报告都使用新目录。

随时可用以下命令查看当前进度：

```bash
inferyard progress --workspace "{{WORKSPACE}}"
```

`progress` 只读取、不写入文件。JSON 会给出每个测评题集的阶段、阻断原因和下一步命令。
需要引擎、运行时校验文件、PID 或服务地址的命令使用显式 shell 变量占位；
执行前请将其替换为真实的本地资产路径和已手动启动的服务信息。

## 长上下文速度（`zh-context-speed`）专用流程

若本工作区仅选择了 `zh-context-speed` 测评题集，请按以下专用流程执行（无需执行常规 `zh-core` / `zh-svg-pelican` 报告汇总步骤）：

1. 使用 `config create --profile context-speed --context-size 65536` 与对应平台引擎参数创建测评配置（支持的上下文长度档位为 `65536`、`131072`、`262144`）。
2. 在独立终端启动所声明的模型服务，并用实际 PID 执行 `config bind` 绑定。
3. 执行 `plan --preset context-speed --config BOUND_CONFIG --out NEW_PLAN` 冻结测试计划。
4. 执行 `run --plan NEW_PLAN/plan.json --output-root NEW_BATCH` 运行批次。
5. 执行 `speed-results --batch NEW_BATCH` 读取 JSON 汇总结果。

每次重新测量请使用新的计划目录与批次目录。

## 1. 检查设备与已有模型

```bash
inferyard device-check --model /path/to/model.gguf --json --out "{{WORKSPACE}}/preflight/device-1"
```

`preflight` 目录已存在，请在其中使用新的子目录。不带模型的检查也可运行，但后续创建测评配置需要一条模型容量建议记录。

## 2. 创建 `zh-core` 测评配置

macOS arm64：

```bash
inferyard config create --workspace "{{WORKSPACE}}" --bundle zh-core --engine /path/to/llama-server --out "{{WORKSPACE}}/candidates/zh-core-1"
```

Windows x64 需先准备固定运行时，并将 `--engine FILE` 替换为 `--runtime-receipt FILE`；Linux x64 或本地已安装的独立引擎可通过 `engine init-installation` 生成清单后传入 `--installation FILE`。
`--workspace` 会自动选取最新的 `preflight` 产物，并将结果根目录设为 `{{WORKSPACE}}/results`（显式传入的 `--preflight` 与 `--results` 优先）。

## 3. 启动模型服务并绑定

查看 `candidate.toml` 中的 `engine.binary_path` 和全部 `engine.startup_args`，在另一个终端手动启动该服务，确认其 PID 与本地监听地址。

```bash
inferyard config bind --candidate "{{WORKSPACE}}/candidates/zh-core-1/candidate.toml" --pid 1234 --endpoint http://127.0.0.1:48857 --out "{{WORKSPACE}}/bound/zh-core-1"
```

请将 `1234` 替换为真实 PID。访问凭据只能通过 `endpoint.api_key_env` 环境变量名引用，请勿将密钥明文写入命令或配置文件。

## 4. 运行 `zh-core` 测评题集

```bash
inferyard run --config "{{WORKSPACE}}/bound/zh-core-1/config.toml"
inferyard progress --workspace "{{WORKSPACE}}"
```

## 5. 可选：为 `zh-svg-pelican` 重复创建、启动、绑定与运行

```bash
inferyard config create --workspace "{{WORKSPACE}}" --bundle zh-svg-pelican --engine /path/to/llama-server --out "{{WORKSPACE}}/candidates/zh-svg-pelican-1"
```

绑定前请确认适合 SVG 输出的生成长度与上下文长度设置，在外部启动或切换服务后绑定至 `{{WORKSPACE}}/bound/zh-svg-pelican-1`，再运行其 `config.toml`。默认常规测评仅要求完成 `zh-core`，`zh-svg-pelican` 已随工作区导出供按需手选；若使用 `init --bundle NAME` 指定了特定测评题集，则按所选范围执行。

## 6. 生成报告

使用 `run` 或 `progress` 返回的运行记录目录路径生成报告（若也运行了 `zh-svg-pelican`，可一并传入）：

```bash
inferyard report --runs CORE_RUN --out "{{WORKSPACE}}/reports/summary-1"
inferyard progress --workspace "{{WORKSPACE}}"
```

报告输出为 `studio.json`，可在 InferYard Studio 中直接打开查看。

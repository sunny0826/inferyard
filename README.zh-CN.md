<p align="left">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/logo-mark-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/logo-mark-light.svg">
    <img src="assets/logo-mark-light.svg" alt="InferYard logo" width="64" height="64">
  </picture>
</p>

# InferYard

[![Listed on Awesome MyGo](https://awesomemygo.dev/badge.svg)](https://awesomemygo.dev/apps/inferyard-studio)

[English](README.md) | 中文

**在自己的硬件上测本地大模型：结果可复现、资源曲线实时可见、每份原始证据都留得住。**

> [!WARNING]
> 本项目目前还在高速迭代中，每个版本都可能有破坏性更新。

公开榜单只能反映模型在别人集群上的表现，说明不了某款量化模型在你手头的电脑和推理引擎上到底答得准不准、跑得快不快、占用多少内存。InferYard 将确定性测评放进原生桌面应用（**InferYard Studio**），由配套 **CLI** 执行子项目驱动：用人工审核并冻结的中文测评题集和长上下文速度测试跑本地服务，实时记录 CPU、内存和可用温度曲线，把每道题的答案、耗时和硬件口径完整留在本地磁盘，生成清晰直观的原生报告——没有云端上传，不用模型当裁判，也不用单一总分掩盖真实取舍。

## 项目核心能力

- **结果可复现，不靠模型当裁判。** 用冻结且经过人工审核的测评题集测试本地模型，按各题适用的固定规则评分，避免裁判模型波动带来的不确定性。
- **不做虚假“总分”，直面真实取舍。** 质量、请求耗时、输出吞吐以及 CPU、内存和可用温度采集分维度独立呈现；无法测量的指标保持为 `null` 并标明原因，绝不补 `0`。
- **完整保留原始证据。** 逐题答案、执行元数据与资源采样均落盘封存，服务关闭后依然可以离线复核，并投影出供 Studio 展示的 `studio.json` 报告。
- **原生桌面工作台。** [InferYard Studio](studio/README.md) 基于 Go 与 MyGo 构建原生桌面界面，涵盖以下能力：
  - **多语言界面（i18n）：** 内置英文与简体中文（在「设置 → 语言」中切换「跟随系统」/「English」/「简体中文」，无需重启即时生效；支持 `MYGO_LOCALE` 环境变量覆盖及 macOS 应用包本地化）。
  - **桌面交互与自更新：** 浅色 / 深色 / 跟随系统主题实时可视化预览、5 套可选强调色主题（默认工程钴蓝）与 5 档界面字号调节（更小 / 小 / 默认 / 大 / 更大）、带悬停提示与无障碍标签的图标化操作按钮、支持实时展示后台状态的系统托盘（自适应单色 `IY` 图标与透明镂空状态圆点、悬停提示、覆盖服务 / 测评队列 / 下载任务 / 本地映射端口的分层快捷菜单，以及开启设置后关闭窗口自动最小化到托盘）、可配置的默认模型下载源（默认 ModelScope，支持切换 Hugging Face）、独立作用域的 HTTP(S) 下载代理，以及自动检查 GitHub Releases 更新与一键 SHA-256 校验自更新。
  - **硬件感知下载与资产管理：** 基于真机实测数据的硬件分档首装推荐（按 Apple Silicon、NVIDIA CUDA、AMD ROCm 与 CPU / CPU+GPU 混合运行档位匹配 `mlx-lm`、`oMLX`、`vllm-metal`、`llama.cpp`、`NInfer` 与 `PolyStrata`，直接展示实测 `zh-core` 得分、解码速度 / 输出吞吐与推荐启动参数）、带引擎简介与一键安装的可扩展多引擎目录（`PolyStrata` 预编译独立引擎、`Strata` 官方 Terminal（签名校验、托管升级）、`llama.cpp`、`mlx-lm` / `oMLX` / `vLLM` 受管 Python 虚拟环境、`NInfer` CUDA 构建）、全面管理所有由本项目下载和安装的引擎与模型（区分受管与已关联、支持安全卸载与取消关联）、Hugging Face 与 ModelScope 镜像、自定义 URL 解析（`model resolve`）、多分片 GGUF、`.ninfer` 容器、`PolyStrata 模型包` 与目录模型流式进度下载与断点续传，以及多根目录模型管理与安全磁盘清理。
  - **测评编排与实时监控：** 自动检测 CLI 版本并在更新后默认一并自动升级 CLI（要求 `uv >= 0.13.6`，仅在升级失败时展示报错提示条）、常规测评题集、「长上下文速度」（`zh-context-speed`：64K / 128K / 256K）与「最佳配置」测评（本机或已配对的远端机器）：「选组合」先以默认参数跑候选引擎 × 模型，再将表现靠前的前 K 组进入调参轮，并按「速度下限 + 质量优先」推荐（整批都有解码速度时按解码速度，否则按输出吞吐）一套引擎 + 模型 + 参数；「调参数」对单个 `llama.cpp` / `vLLM` / `oMLX` 组合跑参数网格（按目标机器在开跑前剔除格式不兼容、无效组合与内存超限，串行执行与中断继续，远端机器掉线时暂停、恢复后可继续，机器 GPU、内存或引擎版本变化后结果标「硬件已变化，结果可能过期」，运行历史与报告页「优选批次」徽章及「查看最佳配置批次」直达按钮与一键存为预设）、引擎状态卡片与 Web UI 直达链接、实时「资源曲线」、应用内通知收件箱与系统通知，以及支持检索筛选与「最佳配置」批次总览的报告浏览。
  - **多机远端管理、双工作区导航与本地端口映射：** 通过同局域网免 IP 配对命令（`inferyardd node join <配对码>`，内置 Ed25519 mTLS 1.3 Hub、自动发现、显式配对确认与三平台用户态自启）或首次安装 / 跨网段单行命令接入多台 Windows / Linux / macOS 机器；通过侧边栏机器切换浮层与统一「机器配置」抽屉完成本机与远端统一重命名、单机/全量在线延迟探测、离线缓存快照查看与安全移除（可选清理缓存报告），远端机器 CLI 落后于 Studio 时可一键「升级」；远端机器与本机共享一致的「推理 ⇄ 测评」双工作区交互：在「推理」工作区涵盖「总览」（硬件推荐组合）、「模型」（远端直连下载与实时进度/取消、显存适配徽标、远端模型目录管理，以及按机器设置下载目录让 Windows 机器可将引擎与模型放到非 C 盘）、「引擎」（平台过滤引擎安装以及远端引擎更新检测与一键升级）与「服务」（统一的「启动模型服务」参数抽屉、先引擎后模型的兼容筛选与多套命名启动预设、HTTP 就绪探测与实时服务进程内存+显存采样，以及按需映射为本机 `127.0.0.1:1800x/v1` OpenAI 服务地址）；在「测评」工作区涵盖「测评」（统一的「新建测评」向导覆盖常规测评题集与「长上下文速度」，在远端机器本机直接执行避免网络往返干扰计时，实时回传进度与「资源曲线」、支持协作式取消与测速结果离线缓存）以及「报告」（远端测评完成后自动生成并同步 v3 `studio.json` 报告至本地缓存，支持跨机同屏并排对比与一键导出跟随当前主题配色的 4 套 2× Retina 高清测评图 PNG）。
  - **内置本地 MCP 服务与 stdio 桥接：** 正常运行的 Studio 在本机 `127.0.0.1` 随机端口提供本地 Streamable HTTP MCP 服务（附带 `0600` 权限的 `mcp-endpoint.json` 与单次启动随机 Bearer token，拒绝非回环 Host 与浏览器 Origin），并通过同一二进制的 `inferyard-studio mcp` 子命令提供桌面 Agent 可用的 stdio 桥接（共享运行中的 `core.Service` 实例、界面状态实时同步、破坏性操作须显式 `confirm: true`）；详见 [Studio 本地 MCP 服务说明](studio/README.md#local-mcp-server)。
- **可独立调用的 CLI 子项目。** [CLI 子项目](cli/README.zh-CN.md)（`inferyard`）负责环境检查、主机测评锁、冻结执行、证据封存、离线核验与报告生成，既在 Studio 底层自动运转，也支持终端与脚本直接调用。

## 开始使用

- **桌面测评**　从 [Releases](https://github.com/sunny0826/inferyard/releases/latest) 下载对应平台的 Studio。在 macOS 上打开 `.dmg` 并将 `InferYard Studio.app` 拖入 `Applications` 后，由于当前安装包未签名，首次启动前需在终端执行以下命令清除隔离属性：

  ```sh
  xattr -dr com.apple.quarantine /Applications/InferYard\ Studio.app
  ```

  启动 Studio 后，本机运行环境（基础目录、`uv >= 0.13.6`、`inferyard` CLI、工作区初始化与设备检查）会在顶部非阻塞状态条自动准备，支持随时取消、重试或就地调整目录、下载源与代理；准备期间可正常查看推荐组合或操作远端机器，就绪后即可下载运行模型或切至「测评」工作区。详见 [Studio 首次使用说明](studio/README.md#pages-and-first-launch)。
- **终端测评**　从 [CLI 说明](cli/README.zh-CN.md)开始。按测评配置参数启动服务，绑定实际 PID 和端点，分别运行测评题集并生成汇总报告。

## 现有测评题集

| 测评题集 | 内容 |
| --- | --- |
| `zh-core` | 120 道中文题：指令遵循、信息提取、知识问答、数学计算、文本分类与结构化输出，各 20 道 |
| `zh-svg-pelican` | 1 道动画 SVG 绘图题，原始证据保留生成内容，Studio 报告页直接展示动图预览，不评质量分 |
| `zh-smoke` | 24 道题（覆盖全部 6 类质量题，每类 4 道），用于快速检查 |
| `zh-context-speed` | 3 段固定提示词，分别对应 64K / 128K / 256K 上下文长度，测量长上下文预填充速度与解码速度，不评质量分 |

常规测评默认运行 `zh-core`（`zh-svg-pelican` 为可选视觉题，可手动勾选或单独运行）。每个测评题集发布前都经过人工审核，详见[测评题集说明](benchmarks/README.md)。

## 支持平台

| 平台 | Studio 界面后端 | 测评与采集范围 |
| --- | --- | --- |
| macOS（Apple Silicon，12+） | Metal | 单次与批量运行、PolyStrata / Strata（Metal）与 `llama.cpp` / `mlx-lm` / `oMLX` / `vllm-metal`、CPU/进程内存/换页及 AppleSMC 温度采集 |
| Windows x64（10/11） | Direct3D 11（支持 WARP 回退） | PolyStrata / Strata（CUDA/HIP）、`llama.cpp` 与 `NInfer` 串行文本运行、原生进程身份与内存采集 |
| Linux x64 | GTK 3 与 OpenGL（支持 CPU 渲染回退） | 单次与批量运行、PolyStrata / Strata（CUDA/HIP）与 `llama.cpp` / `vLLM`、CPU/内存采集 |

表中列出实现范围。自动化原生桌面 UI 验收目前运行在 macOS（Apple Silicon）上，Windows 与 Linux 的原生窗口交互暂未纳入自动化 UI 测试覆盖。

## 设计原则与边界

- **本地优先，按需分享。** 模型、运行记录与报告默认均保存在本机磁盘。GitHub 登录（`inferyard auth login` 或 Studio 设置页）完全可选，仅在你主动分享已封存测评摘要（可署名或匿名）到社区榜单时才会上传。
- **受控的服务所有权。** Studio 仅启动并停止自己启动的本机模型服务（从不自动重启），也支持在 PID 与启动时间核验后连接你手动启动的本机服务。
- **明确的边界。** InferYard 不用模型当裁判，不把质量、速度和内存合成单一排名，不做云端集群编排，也不测试图像或音频模型。

## 文档

| 主题 | 链接 |
| --- | --- |
| 下载 Studio 安装包 | [GitHub Releases](https://github.com/sunny0826/inferyard/releases/latest) |
| Studio 各页面说明、多语言与构建方式 | [Studio 说明](studio/README.md) |
| CLI 子项目与命令行用法 | [CLI 说明](cli/README.zh-CN.md) |
| 冻结测评题集说明 | [测评题集说明](benchmarks/README.md) |
| 全仓中英对照术语表 | [术语表](report/glossary.md) |
| 本地源码开发与调试命令 | [本地开发命令](tools/README.md) |
| 参与贡献 | [CONTRIBUTING.md](CONTRIBUTING.md) |
| 版本变更记录 | [变更记录](cli/CHANGELOG.md) |

## 致谢

感谢以下项目：

- [PolyStrata](https://github.com/simplexai-labs/PolyStrata)
- [Strata](https://github.com/Niko1221/Strata)
- [llama.cpp](https://github.com/ggml-org/llama.cpp) / [PrismML-Eng/llama.cpp](https://github.com/PrismML-Eng/llama.cpp)
- [mlx-lm](https://github.com/ml-explore/mlx-lm)
- [oMLX](https://github.com/jundot/omlx)
- [vLLM](https://github.com/vllm-project/vllm) / [vllm-metal](https://github.com/vllm-project/vllm-metal)
- [KVMem / NInfer](https://github.com/kvmem/kvmem)
- [MyGo](https://github.com/egoist/mygo) / [onevra](https://github.com/oneo-me/onevra)
- [Dots Engine](https://dotsengine.dev)

## 许可证

[MIT](LICENSE) — 其中 `studio/internal/dots` 移植自 [Dots Engine](https://dotsengine.dev/license)，适用 [MIT + Commons Clause](studio/internal/dots/LICENSE) 条款。

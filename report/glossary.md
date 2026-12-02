# InferYard 中英对照术语表 (Bilingual Glossary)

本表是全仓库（`studio/` 多语言界面、`cli/` 输出与文档、`benchmarks/`、根级 `README` 及 `report/` 测评报告）统一的**中英文标准术语真相源**。

- 新增或修改 Studio `l10n`（`en.json` / `zh-Hans.json`）、CLI 文案、项目文档与测评报告时，严格采用本表标准译名，禁止自造同义词或使用口语黑话。
- `report/` 下的各篇测评报告直接引用本表术语，不在报告正文内重复展开概念解释。

---

## 一、测评体系、题集与工作流 (Benchmarks, Task Sets & Workflows)

| 中文标准术语 | English Standard Term | 定义与口径说明 |
| :--- | :--- | :--- |
| **测评** | **Benchmark** | 对本地模型服务执行确定性质量、速度或资源测量的统称（全仓统一用“测评”，不混用“评测”）。 |
| **测评题集** | **Task Set** | 人工审核并冻结的测试题目集合（CLI 命令与 Schema 字段名保留 `bundle`）。 |
| **测评配置** | **Benchmark Config** | 声明目标引擎、模型、启动参数与生成条件的配置文件（`config.toml`）。 |
| **长上下文速度** | **Long-Context Speed** | 固定 `64k / 128k / 256k` 档位测量预填充速度与解码速度的测试模式（题集标识 `zh-context-speed`）。 |
| **最佳配置** | **Best Config** | 自动对比多套候选组合并推荐最优配置的模式，包含 **选组合**（**Pick Combo**）与 **调参数**（**Tune Parameters**）两种方式；运行历史归属徽章称 **优选批次**（**Config Batch**）。 |
| **`zh-core`**（**中文综合能力**） | **`zh-core`** (**Chinese Core**) | 内置 120 题中文综合测评题集，含以下 6 个固定类别（每类 20 题）：<br>• **指令遵循** ↔ **Instruction Following** (`instruction`)<br>• **信息提取** ↔ **Information Extraction** (`extraction`)<br>• **知识问答** ↔ **Grounded Q&A** (`qa`)<br>• **数学计算** ↔ **Math & Logic** (`math`)<br>• **文本分类** ↔ **Text Classification** (`classification`)<br>• **结构化输出** ↔ **Structured Output** (`structured`) |
| **`zh-core` 得分** | **`zh-core` Score** | `zh-core` 120 道题中回答通过的题数与通过率（如 `98/120 (81.7%)`）。 |
| **六类分项得分** | **Category Breakdown** | 按“指令遵循 / 信息提取 / 知识问答 / 数学计算 / 文本分类 / 结构化输出”顺序排列的单类通过题数（每项满分 `20`）。 |
| **受管** / **已关联** | **Managed** / **Linked** | **受管**：由 Studio 或 CLI 下载、安装并管理生命周期的引擎/模型/服务；**已关联**：用户自行安装并手动注册路径的外部资产。 |

---

## 二、速度、吞吐与耗时指标 (Speed, Throughput & Latency Metrics)

| 中文标准术语 | English Standard Term | 定义与口径说明 |
| :--- | :--- | :--- |
| **`token`** | **`token`** | 模型分词与计费/计速的基本单位（1 个 `token` 约合 0.6–0.8 个汉字或 0.75 个英文单词）。 |
| **`tok/s`** | **`tok/s`** | 界面、文档与报告统一使用的速率单位（每秒 `token` 数；CLI 底层观测 Schema 枚举保留 `token/s`）。 |
| **预填充速度** *(表头简称：**预填充**)* | **Prefill Speed** *(short: **Prefill**)* | 模型读取并处理输入提示词的速率（单位：`tok/s`）。 |
| **首字延迟** | **Time to First Token (`TTFT`)** | 从发出请求到收到模型首个输出词的等待时间（单位：`s` 或 `ms`；CLI 流式分块指标细分为 **首内容延迟** `First Content Latency` 与 **首答案延迟** `First Answer Latency`）。 |
| **解码速度** *(表头简称：**解码**)* | **Decode Speed** *(short: **Decode**)* | 扣除预填充与网络往返耗时后，引擎连续生成文本的逐题中位数速率（单位：`tok/s`）。 |
| **输出吞吐** | **Output Throughput** | 客户端侧从发出请求到接收完毕的端到端输出速率（包含预填充与请求转发耗时，单位：`tok/s`）。 |
| **请求耗时** | **Request Latency** | 完成单次请求的端到端耗时，汇总统计使用 **中位请求耗时**（**Median Request Latency**, `p50`）与 **P95 请求耗时**（**P95 Request Latency**, `p95`）；网络连接探测往返时间称 **延迟**（**Latency**）。 |

---

## 三、显存、内存与运行方式 (Memory & Execution Modes)

| 中文标准术语 | English Standard Term | 定义与口径说明 |
| :--- | :--- | :--- |
| **专用显存** *(简称：**显存**)* | **Dedicated VRAM** *(short: **VRAM**)* | 独立显卡板载物理显存占用量（单进程显卡占用称 **服务显存** / **Service VRAM**）。 |
| **共享显存** | **Shared GPU Memory** | 独立显存不足时操作系统显卡驱动自动借用的系统内存；集成显卡无独立显存时称 **共享系统内存**（**Shared System Memory**）。 |
| **统一内存** | **Unified Memory** | Apple Silicon 架构下 CPU 与 GPU 直接共享的物理内存。 |
| **进程内存** | **Process Memory** | 单个推理服务进程占用的常驻物理内存（服务监控称 **服务进程内存** / **Service Process Memory**；macOS 下内核管理的 Metal 缓冲区不完全计入此项）。 |
| **系统内存** | **System Memory** | 电脑物理内存（RAM）。运行期全系统已用物理内存最高值称 **峰值系统内存**（**Peak System Memory**）；单服务采样最高值称 **峰值内存**（**Peak Memory**）。 |
| **可用内存** | **Available Memory** | 当前系统可分配给新任务使用的物理内存余量。 |
| **全显存运行** | **Full VRAM** | 模型权重与 KV 缓存全部装入独立显卡专用显存运行，不借用系统内存计算。 |
| **CPU+GPU 混合运行** | **CPU+GPU Hybrid** | 模型体积超出专用显存容量时，部分层放入显卡显存、其余层放入系统内存由 CPU 与 GPU 协同计算。 |
| **SSD 按需加载** | **SSD On-Demand Streaming** | 模型体积接近或超过物理内存容量时，常驻层留驻内存、其余专家权重从固态硬盘动态流式读取。 |

---

## 四、模型架构、格式与量化精度 (Model Architectures, Formats & Quantization)

| 中文标准术语 | English Standard Term | 定义与口径说明 |
| :--- | :--- | :--- |
| **全参数模型** | **Dense Model** | 每生成 1 个 `token` 均调用全部参数的常规模型架构。 |
| **混合专家模型 (`MoE`)** | **Mixture-of-Experts Model (`MoE`)** | 总参数量大、但每次生成仅激活部分专家子模块的架构（如 `35B-A3B` 表示总参数 35B、单次激活 3B）。 |
| **传统注意力模型** | **Full-Attention Model** | 全部层采用标准注意力机制，KV 缓存随输入长度线性增长的模型（如 `Qwen3-8B`）。 |
| **混合注意力模型** | **Hybrid-Attention Model** | 结合线性注意力/状态空间层与标准注意力，大幅降低长上下文 KV 缓存占用的架构（如 `Qwen3.5` / `3.6` / `3.8`）。 |
| **思考模式**（**开启** / **关闭**） | **Thinking Mode** (**On** / **Off**) | 控制模型是否在最终答案前输出内部推理过程（对应 CLI `--reasoning-mode {on,off}`；不与表示模型计算的“推理 / Inference”混称）。 |
| **量化精度** | **Quantization Precision** | 模型权重压缩规格，如 8 位（`8bit`、`Q8_0`）、6 位（`6bit`）、4 位（`4bit`、`mxfp4`、`OptiQ-4bit`、`Q4_K_M`、`UD-Q4_K_XL`、`MXFP4-Q8`）及 2–3 位（`3bit`、`IQ3_XXS`、`Q2_0`、`PQ2_0`、`IQ2_XXS`）。 |
| **`GGUF`** (`.gguf`) | **`GGUF`** (`.gguf`) | `llama.cpp` 生态通用的单文件（或多分片）模型格式。 |
| **目录模型** | **Directory Model** | 包含配置文件、分词器与多分片权重（如 MLX 或 Hugging Face Safetensors）的文件夹模型格式。 |
| **PolyStrata 模型包** | **PolyStrata Pack** | `PolyStrata` 引擎受管下载与预处理的专用模型包格式（内部标识 `strata_pack`）。 |
| **NInfer 容器** (`.ninfer`) | **NInfer Container** (`.ninfer`) | `NInfer` 引擎专用的模型容器格式，可同时封装主干权重与 `MTP` 预测头。 |

---

## 五、上下文、KV 缓存与加速机制 (Context, KV Cache & Acceleration)

| 中文标准术语 | English Standard Term | 定义与口径说明 |
| :--- | :--- | :--- |
| **上下文长度** | **Context Length** | 单次会话允许“输入 + 输出”容纳的最大 `token` 数（如 `8K = 8,192`、`32K = 32,768`、`64K = 65,536`；选择档位称 **上下文档位** / **Context Tier**）。 |
| **KV 缓存** | **KV Cache** | 推理过程中用于保存前文历史键值状态的显存/内存缓存空间。 |
| **KV 缓存精度** | **KV Cache Precision** | KV 缓存的数据存储精度，常见档位：`f16`（16 位未压缩）、`q8_0` / `INT8` / `fp8`（8 位压缩，省约一半缓存空间）、`q4_0`（4 位压缩）。 |
| **KV 缓存分层** | **KV Cache Tiering** | 将当前活跃上下文保留在专用显存、将较早历史 KV 缓存分页换出至系统内存的调度机制。 |
| **推测解码** | **Speculative Decoding** | 先由轻量草稿模块预测多个候选词、再由主模型一次性并行校验的通用无损加速机制。 |
| **多词并行预测 (`MTP` / `MTP4`)** | **Multi-Token Prediction (`MTP` / `MTP4`)** | 利用模型原生训练的辅助预测头实现的推测解码（`MTP4` 表示单步最多预测 4 个候选词）。 |
| **预测采纳率** | **Acceptance Rate** | 推测解码或多词并行预测中，候选词通过校验并被直接采纳的百分比。 |

---

## 六、参测推理引擎与常用启动参数 (Engines & Launch Flags)

| 中文标准名称 / 参数 | English Standard Name / Flag | 说明 |
| :--- | :--- | :--- |
| **官方 `llama.cpp`** | **Official `llama.cpp`** | `ggml-org` 官方构建版本（目录徽标：**官方原版（ggml-org）** / **Official (ggml-org)**）。 |
| **`llama.cpp`（PrismML 分支）** | **`llama.cpp` (PrismML Fork)** | PrismML 团队维护的衍生分支，Studio 内置下载源，额外支持 1–2 bit 量化算子（目录徽标：**PrismML 分支** / **PrismML Fork**）。 |
| **`mlx-lm`** | **`mlx-lm`** | Apple Silicon 原生 MLX 目录模型推理引擎（统一使用小写 `mlx-lm`）。 |
| **`vLLM`** / **`vllm-metal`** | **`vLLM`** / **`vllm-metal`** | 高吞吐目录模型推理引擎及其 Apple Silicon Metal 后端版本。 |
| **`PolyStrata`** | **`PolyStrata`** | 面向混合专家模型（`MoE`）优化的高性能推理引擎（支持 GPU 全量加载与 SSD 按需加载）。 |
| **`NInfer`** | **`NInfer`** | 随社区 `KVMem` 项目发布的 CUDA 原生推理引擎，支持 `.ninfer` 容器、`MTP`、`INT8` KV 缓存与 `KVMem` 缓存分层。 |
| **`KVMem`** | **`KVMem`** | 社区独立 KV 缓存分层服务（`llama-kvmem-server`）。 |
| `-c <数值>` | `-c <tokens>` | 指定 `llama.cpp` / `PolyStrata` 最大上下文长度。 |
| `-ngl <数值 / auto>` | `-ngl <layers / auto>` | 指定加载至 GPU 的模型层数（**GPU 层数** / **GPU Layers**）。 |
| `-fa on` | `-fa on` | 开启 **Flash Attention**，加速预填充并降低 KV 缓存开销。 |
| `-ctk <精度> -ctv <精度>` | `-ctk <type> -ctv <type>` | 指定 `llama.cpp` / `KVMem` 的 KV 缓存精度（如 `-ctk q8_0 -ctv q8_0`）。 |
| `--no-mmap` | `--no-mmap` | 关闭操作系统文件内存映射（`mmap`），直接读取权重以减少系统内存占用。 |
| `--no-kvmem` / `--no-prefix-reuse` | `--no-kvmem` / `--no-prefix-reuse` | 在 `NInfer` 逐题基准测试中关闭 KV 缓存分层与跨请求前缀缓存复用。 |
| `sudo sysctl iogpu.wired_limit_mb=<MB>` | `sudo sysctl iogpu.wired_limit_mb=<MB>` | 临时调整 macOS 允许 GPU 锁定的统一内存上限（设为 `0` 恢复系统默认）。 |

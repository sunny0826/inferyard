# Node Dispatch Payloads

## 正式模板（formal）

把 `<...>` 替换后整段作为 prompt 发送。计划 JSON 原样内嵌，节点不得修改。

````text
【多端正式批测】run_id=<RUN_ID> · <NODE>

你是执行节点，只做下面 3 步，不做任何判断、不改计划、不加测、不停下来提问。版本由计划里的 `expected_version` 校验，无需另查。

1. 把下面的计划原样写入 <PLAN_PATH>：

```json
<PLAN_JSON>
```

2. 用 lody_automation 的 run 类型托管长任务（进程退出会唤醒本会话）：
   command: inferyard
   args: ["matrix", "run", "--plan", "<PLAN_PATH>", "--out", "<OUT_DIR>"]
3. 被唤醒后回报：
   - 退出码和 stdout 最后一行 JSON
   - 仅当该 JSON 含 `details.summary` 时，附上该文件全文（否则目录里的 summary 可能是上一次的）
   - 退出码为 2 时附上 stderr 中的 `[matrix]` 行

不要重试，也不要删除 <OUT_DIR>；是否续跑由协调者决定。
````

续跑（协调者确认环境已修复后）用 `lody_session_chat` 发给同一节点会话：

```text
环境已修复。用同一计划和同一目录续跑：重复第 2、3 步，不要修改 <PLAN_PATH>，不要清空 <OUT_DIR>。
```

## 探索模板（exploration）

```text
【多端探索】<NODE> · <主题>
目标：<例如：找到目标 macOS 节点能跑的 GLM-5.3 量化版并试跑 zh-smoke>
约束：不覆盖全局安装；不自动重启模型服务；不越过 HostLock；结束后停掉自己起的服务。新装受管引擎必须走 `inferyard engine prepare` / `prepare-venv` / `prepare-polystrata` 落盘到工作区 `engines/`，禁止手搓 `uv venv`、手动解压或把外部二进制清单放进 `engines/`。
产出：结论 + 可直接写进 matrix 计划的 engines/models 条目（绝对路径、family）。
本轮结果不进正式榜单。
```

## 平台前置步骤

正式轨道只允许一项 matrix 之外的操作：macOS 64GB 节点跑 M-B 组时需要调高 GPU 可用内存（matrix 不能 sudo）。

| 节点 | 第 2 步之前 | 第 3 步回报之前 |
| --- | --- | --- |
| `<mac-node>`（仅含 M-B 组的计划） | `sudo sysctl iogpu.wired_limit_mb=57344` | `sudo sysctl iogpu.wired_limit_mb=0` |

升级 CLI、停进程、按正式命令安装引擎（`engine prepare` / `prepare-venv` / `prepare-polystrata`）、下载模型、`assets scan` 属于准备工作，用探索模板单独派发，并在正式派发前完成。

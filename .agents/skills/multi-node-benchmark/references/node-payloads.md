# Node Dispatch Payloads

## 正式模板（formal）

把 `<...>` 替换后整段作为 prompt 发送。计划 JSON 原样内嵌，节点不得修改。

````text
【多端正式批测】run_id=<RUN_ID> · <NODE>

你是执行节点，只做下面 4 步，不做任何判断、不改计划、不加测、不停下来提问。

1. 确认 `inferyard --version` 为 <VERSION>；不一致就停止，回报实际版本。
2. 把下面的计划原样写入 <PLAN_PATH>：

```json
<PLAN_JSON>
```

3. 用 lody_automation 的 run 类型托管长任务（进程退出会唤醒本会话）：
   command: inferyard
   args: ["matrix", "run", "--plan", "<PLAN_PATH>", "--out", "<OUT_DIR>"]
4. 被唤醒后回报：
   - 退出码和 stdout 最后一行 JSON
   - <OUT_DIR>/matrix-summary.json 全文
   - 退出码为 2 时附上 stderr 中的 `[matrix]` 行

不要重试，也不要删除 <OUT_DIR>；是否续跑由协调者决定。
````

续跑（协调者确认环境已修复后）用 `lody_session_chat` 发给同一节点会话：

```text
环境已修复。用同一计划和同一目录续跑：重复第 3、4 步，不要修改 <PLAN_PATH>，不要清空 <OUT_DIR>。
```

## 探索模板（exploration）

```text
【多端探索】<NODE> · <主题>
目标：<例如：找到 64G 能跑的 GLM-5.3 量化版并试跑 zh-smoke>
约束：不覆盖全局安装；不自动重启模型服务；不越过 HostLock；结束后停掉自己起的服务。
产出：结论 + 可直接写进 matrix 计划的 engines/models 条目（绝对路径、family）。
本轮结果不进正式榜单。
```

## 平台前置步骤（matrix 之外，由节点 agent 执行）

| 节点 | 前置 | 收尾 |
| --- | --- | --- |
| `San3an-win` | 停掉 `inferyard.exe` / `llama-server.exe` 再升级（文件锁） | — |
| `64G` M-B | `sudo sysctl iogpu.wired_limit_mb=57344` | `sudo sysctl iogpu.wired_limit_mb=0` |
| `omarchy` | 模型走 `--source modelscope` + 固定 commit，下载用 `--resume` | `inferyard assets scan` |

需要前置步骤时，在正式模板第 2 步前插入这一行，收尾命令放在第 4 步回报前执行。

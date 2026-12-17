# biu

用 `biu` 开启一个聊天，之后直接说目标、补需求或追问结果。当前对话中的 Agent 是 Router，负责派工、跟进和交付。Worker 按授权读源码、做改动、跑测试，并交回证据和未测项。biu 在本机运行 Worker，为每次调用保留任务号、结果和日志。

## 安装与使用

需要 macOS、Go 1.22 或更新版本、Xcode Command Line Tools，以及已安装并完成必要登录的 Worker CLI。在 biu 源码目录执行以下命令。已有配置会保留。

```sh
mkdir -p "$HOME/.biu/bin" "$HOME/.agents/skills/biu"
CGO_ENABLED=1 go build -o "$HOME/.biu/bin/biu" .
if [ ! -e "$HOME/.biu/config.json" ] && [ ! -L "$HOME/.biu/config.json" ]; then
  cp -n profiles/codex/config.json "$HOME/.biu/config.json"
fi
install -m 0644 skills/biu/SKILL.md "$HOME/.agents/skills/biu/SKILL.md"
"$HOME/.biu/bin/biu" --help
```

首次安装会复制 [Codex 配置示例](profiles/codex/config.json)。确认 `~/.biu/config.json` 中的默认 Worker 和 CLI 可执行文件路径适用于本机。模型默认由 CLI 选择。Router 和 Worker 可以用不同的兼容工具，也可以用同款工具的不同会话。

在业务项目的新聊天发送「biu，给导入工具加一条校验，缺少必填列时指出列名」，也可以显式选择 biu 技能后直接说需求。每个聊天启用一次。Router 会在约定的开发目录主动派 Worker 实现和自测。只想了解现状、比较仓库或出方案时，Router 用只读 Worker。首次派工用默认 Worker，用户也可以点名已配置的 Worker。

```mermaid
sequenceDiagram
    actor U as 用户
    participant R as Router
    participant B as biu
    participant W as Worker
    participant V as 独立复核会话
    U->>R: 提出需求或追问
    alt 已有证据足够
        R-->>U: 用现有证据回答
    else 需要读源码、改动或测试
        R->>B: 按本轮需求派工
        B->>W: 启动或续接会话，记录本轮任务
        W-->>B: 返回结果和证据
        B-->>R: 提供状态、结果和日志
        opt 需要独立复核
            R->>B: 创建只读复核任务
            B->>V: 让独立会话取证
            V-->>B: 返回复核证据
            B-->>R: 提供复核结果和日志
        end
        opt 有可复现的缺陷
            R->>B: 新建返工任务，附复现步骤和证据
            B->>W: 优先续接实现会话修复并自测
            W-->>B: 返回新证据
            B-->>R: 提供返工结果和日志
        end
        R-->>U: 核对证据后交付，或说明具体错误
    end
```

| 接着说 | Router 会做什么 |
| --- | --- |
| 再补一下，一次列出所有缺失的列。 | 新建本轮任务，同主题且范围相同时优先续接最新的实现会话。 |
| 刚才怎么验证的？ | 查看已有结果和日志，直接说明实测内容。本次追问增加零次调用。 |
| 请独立复核一次。 | 新开只读会话。后续复验可沿用该复核会话，发现缺陷可交回实现会话。 |
| 停一下。 | 停止相应任务及已跟踪的子进程，保留日志和已写文件。 |

每次派工有自己的任务号和完整要求。Router 按当前聊天的主题记住实现和独立复核的任务号，用户可以一直用自然语言交流。用户要求、项目约定或关键疑点需要独立证据时，Router 才派独立复核。复核会话按原始需求、验收标准和范围独立取证。派发失败时报告原始错误和已有日志，本轮结束。工作区变化使证据失效时，补验受影响的部分。无法补证时说明具体缺口。

## 查看状态和日志

让 Router 给出任务号，或在终端把下面的示例 ID 换成实际值。

```sh
"$HOME/.biu/bin/biu" status task-123456
```

```mermaid
stateDiagram-v2
    [*] --> running
    running --> succeeded: 收到有效交付
    running --> failed: 执行或交付失败
    running --> stopped: 停止任务
    succeeded --> [*]
    failed --> [*]
    stopped --> [*]
```

一个任务对应一次调用。`succeeded` 表示执行成功且有有效结果，Router 区分 Worker 自述、进程退出和实测证据，再判断是否满足需求。`status` 提供实际工作目录、Worker 和 `log_dir` 等信息。默认日志随任务保存在 `~/.biu/tasks`。

| 要查什么 | 日志文件 |
| --- | --- |
| Worker 收到的完整要求、范围和续接来源 | `worker.input.json` |
| 实际启动命令、目录和请求续接的原生会话 ID | `worker.command.json` |
| 结论、证据和未测项 | `worker.stdout.json` |
| Worker 的诊断和退出记录 | `worker.stderr.log`、`worker.exit.json` |
| 开启 `session: codex` 时的原始工具事件 | `worker.events.jsonl` |

Router 可用工具事件交叉核对实际命令及输出。biu 将事件日志保存在本机任务目录。日志可能包含原始命令、输出或代码，分享前先脱敏。

启动失败时，结合现有日志和 `status` 的原因定位。若终端会在命令结束后回收后台进程，使用 `--wait` 等同一次调用完成。要清理已结束的任务，可在相关进程退出后运行 `biu delete ID`，业务目录里的文件会保留。

## 配置 Worker

每个条目有唯一的 `name` 和 `command`，`default_worker` 指向其中一个。`command` 配置启动本机受信任的程序和参数。`session` 设为 `codex` 时，兼容的 Codex CLI 支持按原生会话 ID 续接只读和写任务。其他配置可省略 `session`，每轮启动新会话。`timeout_seconds` 控制一次调用的超时，默认 1800 秒。

`BIU_HOME` 指定数据目录，默认 `~/.biu`。优先读取该目录的 `config.json`，缺失时读取 `~/.biu/config.json`。也可用 `BIU_CONFIG` 直接指定配置文件。数据目录应放在任务工作区之外。终端和 Router 需要用同一 `BIU_HOME` 才能访问同一组任务。

## 手动派工与 Worker 接入

在目标开发目录运行 biu，派工请求从标准输入读取。`goal` 包含本轮的完整目标、授权范围与可核验的标准。`worker` 可选，用于指定已配置的 Worker。只读请求默认读取当前目录，也可通过 `repositories` 指定目录。相对路径按当前目录解析，首项是 Worker 的工作目录。写任务使用当前目录。

```sh
biu_bin="$HOME/.biu/bin/biu"
printf '%s\n' '{"goal":"比较两个工具如何处理缺失列，给出文件位置和依据","repositories":["tool-a","tool-b"]}' | "$biu_bin" --wait run --readonly
printf '%s\n' '{"goal":"保留导入行为，缺少必填列时列出所有缺列。运行正常输入和缺列样例"}' | "$biu_bin" --wait run --write
```

| 命令 | 用途 |
| --- | --- |
| `biu [--wait] run (--readonly\|--write) [--resume ID]` | 派发一次并输出新任务号。`--wait` 在前台等待本轮结束。 |
| `biu status ID` | 查看任务状态、结果和日志位置。 |
| `biu stop ID` | 停止任务。 |
| `biu delete ID` | 删除已结束任务的记录与日志。 |

续接时用 `--resume ID` 指定会话中最新的可用成功任务，保持模式、目录范围、Worker 和配置一致。同一个来源只能用于续接一次。仍需提供本轮完整 `goal`。显式续接失败会返回错误，本轮结束。

Worker 从标准输入读取 JSON。字段有 `task_id`、`mode`（`readonly` 或 `write`）、`goal`、`instructions`、`repositories`、`worker`，续接时另有 `resume_from`（来源任务号）。最终结果经标准输出提供，诊断写到标准错误。`summary` 为非空字符串，`evidence` 为至少含一条非空字符串的数组，`untested` 为可选字符串数组。以下内容是返回格式示例。

```json
{"summary":"缺列时报告全部列名","evidence":["运行缺列样例，退出码为 1，输出包含缺少的两列"],"untested":["大文件导入"]}
```

自定义命令可用独立参数 `{action}` 和 `{sandbox}`。`{action}` 对应 `readonly` 或 `write`，`{sandbox}` 对应 `read-only` 或 `workspace-write`。biu 通过受支持的 Codex 沙箱或 macOS 写保护执行只读任务。写入权限由 Worker CLI 按配置执行。开启 Codex 会话时，CLI 需要支持 `exec --json -o FILE` 和按原生 ID 续接，配置保留 `-s {sandbox}`，会话参数由 biu 管理。续接可对照 `worker.command.json` 的 `requested_session_id` 和 `worker.exit.json` 的 `session_id`。

回归命令和真实聊天用例见 [TESTING.md](TESTING.md)。

## 卸载

先等正在运行的任务结束，或在原 `BIU_HOME` 中执行 `biu stop ID`，确认相关进程已退出。下面的命令移除已安装的程序和技能，保留配置和历史。

```sh
if [ -L "$HOME/.local/bin/biu" ] && [ "$HOME/.local/bin/biu" -ef "$HOME/.biu/bin/biu" ]; then
  rm -f "$HOME/.local/bin/biu"
fi
rm -f "$HOME/.biu/bin/biu" "$HOME/.agents/skills/biu/SKILL.md"
rmdir "$HOME/.agents/skills/biu" 2>/dev/null || true
```

确认无需保留默认配置和任务历史后，可删除默认数据目录。

```sh
rm -rf "$HOME/.biu"
```

如设置过 `BIU_HOME` 或 `BIU_CONFIG`，到相应位置清理 biu 的数据和配置。Codex 的原生会话由 Codex 管理。

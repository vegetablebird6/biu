# Worker 接入指南

## 配置格式

配置文件包含 `workers` 和 `default_worker`。`name` 是点名和设置 `default_worker` 时使用的唯一名称，例如 `codex-worker` 或 `traecli-worker`。`command` 是启动受信任程序的参数数组，第一项为 CLI 的绝对路径或 `PATH` 中的命令名，例如 `codex` 或 `traecli`。多个条目可以共用同一个 `command`。`timeout_seconds` 控制一次调用的超时，默认 1800 秒。

- `{action}` 展开为 `readonly` 或 `write`。
- `{sandbox}` 展开为 `read-only` 或 `workspace-write`。
- 两个占位符都需要单独作为一个参数。使用兼容 CLI 时，以 `"-s", "{sandbox}"` 传入当前模式。
- biu 通过受支持的 Codex 沙箱或 macOS 写保护执行只读任务。写入权限由 Worker CLI 按配置执行。

`session` 选择 biu 用于续接的协议。[Codex 示例](profiles/codex/config.json) 使用 `session: codex`。该协议要求 CLI 支持 `exec --json -o FILE` 和按原生会话 ID 续接，配置保留 `-s {sandbox}`，由 biu 管理会话和输出参数。

省略 `session` 时，每次派工启动新会话。[TRAE CLI 示例](profiles/traecli/config.json) 采用这种配置。`traecli exec resume` 可以恢复原生会话，但 biu 会在只读任务结束时清理临时会话目录。仅添加 `session` 无法保留这段历史。

## 手动派工

在目标项目或 worktree 中运行 biu，从标准输入传一个 JSON 对象。用 `goal` 写清本轮目标、授权范围和验收条件。点名时用 `worker` 填已配置的名称，例如 `"worker":"traecli-worker"`。

只读请求默认读当前目录，也可以从包含多个项目的目录调用，并在 `repositories` 中列出要读的目录，例如 `["tool-a","tool-b"]`。相对路径按调用目录解析，第一项目录是 Worker 的工作目录。

下面的只读例子在 biu 源码目录运行。

```sh
printf '%s\n' '{"goal":"读取 go.mod，报告模块名和声明的 Go 版本，并指出依据所在行"}' |
  "$HOME/.biu/bin/biu" --wait run --readonly
```

写任务以调用时的当前目录作为工作目录。下面的示例先进入一个新建的临时目录，只在其中创建并验证一个样例文件。任务结束后可按输出路径查看样例。

```sh
(
  set -e
  biu_demo_dir=$(mktemp -d)
  cd "$biu_demo_dir"
  printf '样例目录 %s\n' "$PWD"
  printf '%s\n' '{"goal":"在当前目录创建 answer.txt，写入一行 ready，读取文件并验证内容"}' |
    "$HOME/.biu/bin/biu" --wait run --write
)
```

| 命令 | 用途 |
| --- | --- |
| `biu [--wait] run (--readonly\|--write) [--resume ID]` | 派发一次并输出新任务号。`--wait` 在前台等待本轮结束。 |
| `biu status ID` | 查看任务状态、结果和日志位置。 |
| `biu stop ID` | 停止任务及已跟踪的子进程。 |
| `biu delete ID` | 删除已结束且进程已退出的任务记录与日志。 |

### 续接任务

在使用支持续接的 Worker 时，用 `--resume ID` 指定同一会话最新且仍可用的成功任务。保持模式、目录范围、Worker 和配置一致。每个来源只能续接一次。仍需提供本轮完整 `goal`，并在多目录只读任务中传入相同顺序的 `repositories`。显式续接失败会返回错误，本轮结束。

例如已完成上面的临时目录写任务，先 `cd` 到上一段打印的「样例目录」，再执行以下命令。把 `task-123456` 换成实际任务号。

```sh
printf '%s\n' '{"goal":"在当前目录把 answer.txt 的内容改为一行 done，读取文件并验证内容"}' |
  "$HOME/.biu/bin/biu" --wait run --write --resume task-123456
```

可对照新任务 `worker.input.json` 的 `resume_from`、`worker.command.json` 的 `requested_session_id` 和 `worker.exit.json` 的 `session_id` 检查续接。

## 调用协议

Worker 从标准输入读取 JSON。字段有 `task_id`、`mode`（`readonly` 或 `write`）、`goal`、`instructions`、`repositories`、`worker`，续接时另有 `resume_from`（来源任务号）。执行和写入范围以本轮请求为准。

标准输出提供最终 JSON，诊断写到标准错误。使用 Codex 会话时，biu 从 CLI 的最后一条回复读取 JSON。结果中的 `summary` 是非空结论，`evidence` 是至少含一条非空字符串的数组，`untested` 是可选的未测项数组。

```json
{"summary":"缺列时报告全部列名","evidence":["运行缺列样例，退出码为 1，输出包含缺少的两列"],"untested":["大文件导入"]}
```

# Worker 接入指南

## 配置格式

配置文件必须包含 `workers` 和 `default_worker`。`name` 是点名和设置默认 Worker 时使用的唯一名称，例如 `codex-worker`、`traecli-worker` 或 `dsh-worker`。`command` 是启动受信任程序的参数数组，第一项为 CLI 的绝对路径或 `PATH` 中的命令名。多个条目可以共用同一个 `command`。`timeout_seconds` 控制一次调用的超时，默认 1800 秒。

新开会话且未点名时，只读用 `default_readonly_worker`，读写用 `default_write_worker`。对应字段未设置或为空时，回退到 `default_worker`。`default_worker` 和所有非空的专用默认项都必须引用已配置的 Worker。续接和重开沿用原 Worker，并检查原有会话与命令配置是否仍然兼容。

- `{action}` 展开为 `readonly` 或 `write`。
- `{sandbox}` 展开为 `read-only` 或 `workspace-write`。
- 两个占位符都需要单独作为一个参数。Codex 和 TRAE CLI 使用 `"-s", "{sandbox}"`，dsh 使用 `"--permission-mode", "{sandbox}"`。
- macOS 按配置的命令名或解析后的程序名识别 `codex`、`trae`、`traecli`、`traex`，并按下文的 headless 协议识别 dsh。这三类 Worker 使用各自的原生只读沙箱，可配置绝对路径或包装脚本。命令日志的 `read_only_guard` 分别为 `codex-read-only`、`trae-read-only` 和 `dsh-read-only`。其他 Worker 使用系统写保护，记录为 `macos-sandbox`。
- Linux 和 Windows 的只读任务需要仓库外的受信任原生 Codex 或 TRAE CLI 程序，Linux 需要 ELF。Windows 上只读和写任务都要求 `command` 指向原生 `.exe`，例如 `codex.exe`，安装入口可能另有 `.cmd` 包装。写入权限由 Worker CLI 按配置执行。
- Windows 只读任务需要 Worker CLI 已具备原生沙箱能力。biu 默认给 Codex 选择 `mxc`，给 TRAE CLI 选择 `unelevated`。自动回归检查配置和参数。真实 CLI 沙箱可用性按[只读保护对照用例](TESTING.md#对照验证真实-cli-的只读保护)在目标环境核对。
- 原生只读任务的程序和状态目录必须位于所有目标工作树之外，符号链接按实际指向检查。Codex 检查 `CODEX_HOME` 及非空的 `CODEX_SQLITE_HOME`，TRAE CLI 检查 `TRAE_HOME` 和 `TRAECLI_HOME`，dsh 检查 `DSH_HOME`。相对状态路径从 Worker 工作目录解析。

Worker 条目可设置 `"supports_resume": true`。省略或填 `false` 时每次开新会话。Codex 和 TRAE CLI 使用 `exec ... -s {sandbox} -`，通过 `--json` 输出事件、`-o FILE` 保存最后一条回复，并用 `exec resume` 按原生会话 ID 续接。dsh 使用下文的 headless 协议。随包示例均启用续接。biu 会拒绝不兼容的命令参数，`true` 和 `--ephemeral` 同时使用也会直接报错。只读任务仍需通过本平台的受信任程序、路径和权限校验。

Codex 和 TRAE CLI 的 `config.json` 沿用本机设置，`custom.json` 显式指定模型和思考强度。配置文件及多 Worker 合并示例见 [README](README.md#配置多个-worker)。

biu 校验原生只读参数并禁止自动升权。用户负责选择信任的 CLI 和包装脚本，确保它们执行原生只读约束。原生沙箱不可用时任务报错。biu 保留 CLI 的规则和工具设置，可能在沙箱之外运行的 MCP、插件和其他外部工具由用户和 CLI 管理权限。

### 可选的模型设置

Codex 和 TRAE CLI 可在 `command` 中单独或同时指定供应商、模型和思考强度。未指定的项沿用 CLI 设置。下面的 JSON 是一个 `workers` 条目，将示例值换成本机 CLI 支持的值。

```json
{
  "name": "codex-worker",
  "supports_resume": true,
  "command": [
    "codex", "exec", "--skip-git-repo-check",
    "-c", "model_provider=\"provider-id\"",
    "-m", "model-id",
    "-c", "model_reasoning_effort=\"high\"",
    "-s", "{sandbox}", "-"
  ]
}
```

TRAE CLI 只读任务沿用原有登录目录，本轮 SQLite 临时目录在任务结束后清理。

### dsh headless

用 [dsh 示例](profiles/dsh/config.json) 配置支持 `headless` 协议的 `dsh-worker`。只读和写任务都由 dsh 加载原有 `DSH_HOME`，默认是 `~/.dsh`。默认 DeepSeek 路由依次从启动环境、工作目录的 `.env` 和 `$DSH_HOME/.env` 读取 `DEEPSEEK_API_KEY`。headless 默认禁用桌面端保存的密钥和登录凭据。

- macOS 只读任务传入 `--permission-mode read-only --approval-policy never`，模型配置和权限预设由 dsh 加载。使用可信的 profile 和插件，并保留 `read-only` 预设中的 `sandbox: read-only` 映射。Linux 和 Windows 的 dsh 仅支持写任务，Windows 的命令须指向原生 `.exe`。
- 启用 `"supports_resume": true` 时，biu 自动加 `--json`，从 `session` 事件读取 `sessionId`，从 `final` 事件读取结果，并在续接时加 `--session-id`。首次和续接调用均以 `-` 结尾，从标准输入接收任务。配置里的权限和审批参数在两次调用中都生效。
- `worker.exit.json` 中的 `usage` 按本轮 `status` 事件中 `phase` 为 `step_end` 的用量汇总。每步的输入量用 `totalTokens` 减去 `outputTokens`，未提供 `totalTokens` 时，将未缓存输入与已上报的缓存读写相加。输入和输出分别汇总为 `input_tokens` 和 `output_tokens`。`cached_input_tokens`、`cache_write_input_tokens` 和 `reasoning_output_tokens` 只汇总明确上报的分项。任一步用量缺失或计数矛盾时，本轮省略 `usage`。

使用 API 中转时，可选用 [dsh 自定义示例](profiles/dsh/custom.json)中的 `dsh-magpie-worker`。biu 只启动 `--profile magpie` 指定的 profile，缺失时直接报错。自定义 profile 须基于 headless 模板，名称可用英文字母、数字或下划线开头，后续也可包含点号和连字符。

仅在 `magpie` 尚未创建时运行以下命令。`--from-default-profile` 会替换已有同名配置。

```sh
dsh --profile magpie --from-default-profile headless --help
```

在 `$DSH_HOME/profiles/magpie/cordis.patch.yml` 配置中转供应商及其模型，用 `agent-default-model` 选择默认模型。通过 `apiKeyEnv` 引用密钥环境变量，在启动 biu 的环境中设置该变量。

```yaml
- id: agent-default-model
  config:
    provider: your-provider-id
    model: your-model-id
```

### 迁移旧配置

升级前，从实际使用的配置文件中删除各 `workers` 条目的旧 `session`、`write_session` 和 `resume` 字段。对支持上述原生续接的 Worker 设置 `"supports_resume": true`，并从 `command` 移除 `--ephemeral`。重装保留个人配置、任务记录和 CLI 会话。改过命令参数时，显式续接原任务可能因校验失败被拒绝。

## 手动派工

在目标项目或 worktree 中运行 biu，从标准输入传一个 JSON 对象。用 `goal` 写清本轮目标、授权范围和验收条件。点名时用 `worker` 填已配置的名称，例如 `"worker":"traecli-worker"`。

只读请求默认读当前目录，也可以从包含多个项目的目录调用，并在 `repositories` 中列出要读的目录，例如 `["tool-a","tool-b"]`。相对路径按调用目录解析，第一项目录是 Worker 的工作目录。

下面的只读例子在 biu 源码目录运行。macOS 或 Linux 使用 shell 管道。

```sh
printf '%s\n' '{"goal":"读取 go.mod，报告模块名和声明的 Go 版本，并指出依据所在行"}' |
  "$HOME/.biu/bin/biu" --wait run --readonly
```

Windows PowerShell 使用 UTF-8 传入请求并读取结果。聊天中的 Router 可以直接使用 `router-rules` 返回的 PowerShell 前缀。

```powershell
& {
    $biuEncoding = [Console]::OutputEncoding
    $OutputEncoding = [System.Text.UTF8Encoding]::new($false)
    try {
        [Console]::OutputEncoding = $OutputEncoding
        '{"goal":"读取 go.mod，报告模块名和声明的 Go 版本，并指出依据所在行"}' |
            & "$HOME\.biu\bin\biu.exe" --wait run --readonly
    } finally {
        [Console]::OutputEncoding = $biuEncoding
    }
}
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
| `biu status ID` | 查看当前状态、轮次、结果和日志位置。 |
| `biu complete ID ROUND` | 核实 Worker 结果和证据后，将已核对的轮次标为 `completed`。 |
| `biu [--wait] reopen ID ROUND [--fresh]` | 在原任务下启动新一轮，标准输入传入 `feedback`。 |
| `biu stop ID` | 停止任务及已跟踪的子进程。 |
| `biu delete ID` | 删除已结束且进程已退出的任务记录与日志。 |

Worker 应在本轮结束前关闭自己启动的后台服务。macOS 和 Linux 的进程跟踪覆盖已发现的子进程。子进程脱离会话且在 biu 发现前已被原父进程弃管时，无法保证它随任务退出。

### 试跑 TRAE CLI

先按本机 CLI 的方式登录。在 biu 解压目录或源码目录运行。下面默认沿用本机模型，需试跑显式配置时可把路径改为 `profiles/traecli/custom.json` 并按账号调整模型和思考强度。`BIU_CONFIG` 仅用于试跑，已有配置保留。示例中的命令名不可用时，在配置副本中填写符合本平台要求的绝对路径，并将 `BIU_CONFIG` 指向该副本。

macOS 或 Linux

```sh
biu_task=$(
  printf '%s\n' '{"goal":"读取 README.md，列出其中的构建目标并指出所在小节"}' |
    BIU_CONFIG="$PWD/profiles/traecli/config.json" "$HOME/.biu/bin/biu" --wait run --readonly
) && "$HOME/.biu/bin/biu" status "$biu_task"
```

Windows PowerShell

```powershell
& {
    $previousConfig = $env:BIU_CONFIG
    $biuEncoding = [Console]::OutputEncoding
    $OutputEncoding = [System.Text.UTF8Encoding]::new($false)
    try {
        $env:BIU_CONFIG = (Resolve-Path .\profiles\traecli\config.json).Path
        [Console]::OutputEncoding = $OutputEncoding
        $biuTask = '{"goal":"读取 README.md，列出其中的构建目标并指出所在小节"}' |
            & "$HOME\.biu\bin\biu.exe" --wait run --readonly
        if ($biuTask) { & "$HOME\.biu\bin\biu.exe" status $biuTask }
    } finally {
        [Console]::OutputEncoding = $biuEncoding
        $env:BIU_CONFIG = $previousConfig
    }
}
```

成功时 `status` 返回 `succeeded`，`worker` 为 `traecli-worker`。结果应列出与 README 一致的 Linux amd64/arm64、macOS arm64 和 Windows amd64 构建目标。

### 续接任务

新增或变更要求另建任务。在同一个 Router 对话中，只读调查、读写和独立复核各自优先续接兼容会话。首次独立复核或需要新的独立意见时开新会话，后续复核或复验优先续接复核会话。职责和本轮授权由 Router 判断。biu 校验来源、模式、工作目录、有序目录范围和 Worker 配置。多目录只读任务须按相同顺序传入 `repositories`。

查该会话最新任务的 `status`，将返回的 `resume_task` 传给 `run --resume`，提供本轮完整 `goal`。`succeeded` 和 `completed` 的任务可提供续接提示。来源被取用后续接提示移除，历史状态、结果和日志继续可查。后继任务成功后，用其 `status` 获取下一次的续接来源。显式续接失败会直接返回错误并结束本轮，无自动重试。

例如已完成上面的临时目录写任务，先 `cd` 到上一段打印的「样例目录」，再执行以下命令。把 `task-123456` 换成实际任务号。

```sh
printf '%s\n' '{"goal":"在当前目录把 answer.txt 的内容改为一行 done，读取文件并验证内容"}' |
  "$HOME/.biu/bin/biu" --wait run --write --resume task-123456
```

可对照新任务 `worker.input.json` 的 `resume_from`、`worker.command.json` 的 `requested_session_id` 和 `worker.exit.json` 的 `session_id` 检查续接。

### 完成与返工

`succeeded` 表示 Worker 调用成功并收到非空最终回复。Router 对照原目标、授权和验收标准核实证据，满足后调用 `biu complete ID ROUND`，状态变为 `completed`。`ROUND` 使用 `status` 给出的当前轮次。

原交付有缺陷时，在任务原 `work_dir` 重开。输入只包含 `feedback`，写清复现、预期、实测与当前授权。原目标、目录范围、模式和 Worker 沿用。

```sh
printf '%s\n' '{"feedback":"节点首轮失败后没有重试。预期最大次数允许时继续执行，请在原授权范围内修复并自测。"}' |
  "$HOME/.biu/bin/biu" --wait reopen task-123456 1
```

处于 `succeeded` 或 `completed` 时可重开，优先续接原会话。原轮次没有会话或会话已被后继任务取用时，重开会在原任务号下启动新会话。恢复 `failed` 或 `stopped` 的任务须显式加 `--fresh`。配置不匹配或实际续接失败时，先报告具体错误。当 Worker 名称、命令和可执行路径均相同，仅关闭 `supports_resume` 时，可显式加 `--fresh` 在原任务号下按单次模式返工，保留旧轮记录。改用不同命令时另建任务。

返工时，biu 在发给 Worker 的任务中附上最近一次交付文本的开头，最多 1000 个字符。若该交付为旧版记录，则附上其摘要。首轮日志位于任务目录根。重开时首轮状态归档到 `rounds/1/state.json`，后续轮次的日志在 `rounds/N`。任务根的 `state.json` 和 `status` 都指向当前轮，`log_dir` 给出当前轮日志路径。

## 调用协议

Worker 从标准输入读取 JSON。字段有 `task_id`、`round`、`mode`（`readonly` 或 `write`）、`goal`、`instructions`、`repositories` 和 `worker`。重开时另有 `feedback`，续接时另有 `resume_from` 和 `resume_from_round`。执行和写入范围以本轮请求为准。

Worker 直接给出非空 UTF-8 文本，写明结论、可核对的证据和未测项，可使用 Markdown。普通 Worker 将最终回复写到标准输出，诊断写到标准错误。使用原生执行协议时，biu 按 CLI 协议校验事件并取得最终回复。

biu 将完整回复保存在 `result.text` 和本轮 `worker.stdout.log`。历史记录中的 `result.summary`、`result.evidence`、`result.untested` 和 `worker.stdout.json` 仍可读取。

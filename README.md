# biu

biu 把聊天里的任务交给本机 Agent CLI。当前对话里的 Agent 是 **Router**，负责理解需求、派工、跟进和交付。**Worker** 在本轮授权范围内读源码、改代码、跑测试，并交回证据。任务有自己的编号，每一轮都有结果和日志。

任务生命周期、续接和权限边界见[设计说明](DESIGN.md)。

## 本机任务看板

安装 biu 后运行 `biu web`，默认打开浏览器。若尚未加入 PATH，可在可执行文件所在目录运行 `./biu web`（Windows PowerShell 为 `.\biu.exe web`）。加 `--no-open` 可手动打开终端中的完整地址，按 `Ctrl+C` 停止看板。

看板内嵌在可执行文件中，可查看当前 `BIU_HOME`（默认 `~/.biu`）的任务列表、历轮结果和日志尾部。启动地址含本次运行的访问凭证，请保留在本机。

用「清理任务」按更新时间筛选，勾选后确认。已完成、失败、已停止和受阻的任务可清理。删除会永久移除所选任务的所有轮次和日志，之后无法按任务 ID 查看或重开，任务改过的代码和文件会保留。勾选后若任务的状态、轮次或更新时间变化，清理会报告冲突，刷新核对后可重新勾选。

## 安装

构建目标为 Linux amd64/arm64、macOS arm64 和 Windows amd64。CI 为这四个目标配置了原生 runner，用模拟 Worker 回归 biu，并做静态检查和打包。各目标的实际运行状态见 [GitHub Actions](https://github.com/vegetablebird6/biu/actions/workflows/ci.yml)。真实 Codex 和 TRAE CLI 联调在 macOS arm64 上验证，其他环境可按[真实 CLI 验收步骤](TESTING.md#真实聊天检查点)检查。

安装前先选好本机的 Worker CLI 并配置凭据。从[最新版本](https://github.com/vegetablebird6/biu/releases/latest)下载对应平台的安装包，解压后按[手动安装](#手动安装)操作。也可以使用 [CI 构建包](TESTING.md#打包)或从源码构建。源码构建需要 Go，macOS 还需要 C 工具链。

### 让 Agent 安装

把下面这段发给能使用本机终端的 Agent。想使用其他 Worker 或显式指定模型，可以把提示词中的配置路径换成[配置选择表](#选择-worker-配置)里的一项。

```text
请按公开仓库 https://github.com/vegetablebird6/biu 的 README 安装 biu CLI 和 Skill。
有对应平台的二进制包就用二进制包，否则从源码构建。保留已有配置。
首次安装使用 profiles/codex/config.json，按所选配置使用 Worker 和模型设置。按 Worker 接入指南确认本机支持的执行模式。
先确认 Worker CLI 的本机实际可执行文件和凭据，再用一次受支持的只读任务检查随包 README.md 中列出的构建目标。
用 status 核对任务号和实测结果。缺少访问权限时报告卡点。
```

### 选择 Worker 配置

首次安装可从下表选择。安装命令默认使用 Codex 的 `config.json`。使用 Codex 或 TRAE CLI 的 `custom.json` 时，按账号可用的模型和思考强度调整示例值。

| Worker | 默认示例 | 自定义示例 |
| --- | --- | --- |
| `codex-worker` | [profiles/codex/config.json](profiles/codex/config.json) | [profiles/codex/custom.json](profiles/codex/custom.json)，`gpt-6.2-sol`，`medium` |
| `traecli-worker` | [profiles/traecli/config.json](profiles/traecli/config.json) | [profiles/traecli/custom.json](profiles/traecli/custom.json)，`deepseek-v4.1-flash-1214`，`max` |
| dsh-worker | [profiles/dsh/config.json](profiles/dsh/config.json)，`dsh-worker`，默认 headless | [profiles/dsh/custom.json](profiles/dsh/custom.json)，`dsh-magpie-worker`，使用 `magpie` profile |

### 手动安装

先取得含 `biu`（Windows 为 `biu.exe`）、`skills` 和 `profiles` 的目录。从源码构建时，切到源码目录，使用 Go 1.22 或更新版本在当前系统执行下列命令。macOS 还需要 Xcode Command Line Tools 提供 cgo 工具链。若用 Git 获取源码，可运行 `git clone https://github.com/vegetablebird6/biu.git`。

| 平台 | 源码构建命令 |
| --- | --- |
| macOS | `CGO_ENABLED=1 go build -o biu .` |
| Linux | `CGO_ENABLED=0 go build -o biu .` |
| Windows PowerShell | `$env:CGO_ENABLED = '0'; go build -o biu.exe .` |

执行对应的安装命令。首次安装想用其他配置时，将 `biu_profile` 或 `$biuProfile` 改为选中的文件路径。已有 `~/.biu/config.json` 时保留原文件，可按[多 Worker 示例](#配置多个-worker)手动合并。

macOS 或 Linux

```sh
(
  set -e
  biu_profile=profiles/codex/config.json
  mkdir -p "$HOME/.biu/bin" "$HOME/.agents/skills/biu"
  install -m 0755 biu "$HOME/.biu/bin/biu"
  install -m 0644 skills/biu/SKILL.md "$HOME/.agents/skills/biu/SKILL.md"
  if [ ! -e "$HOME/.biu/config.json" ] && [ ! -L "$HOME/.biu/config.json" ]; then
    cp -n "$biu_profile" "$HOME/.biu/config.json"
  fi
  "$HOME/.biu/bin/biu" --help
)
```

Windows PowerShell

```powershell
$biuProfile = '.\profiles\codex\config.json'
New-Item -ItemType Directory -Force "$HOME\.biu\bin", "$HOME\.agents\skills\biu" | Out-Null
Copy-Item .\biu.exe "$HOME\.biu\bin\biu.exe" -Force
Copy-Item .\skills\biu\SKILL.md "$HOME\.agents\skills\biu\SKILL.md" -Force
$biuConfig = "$HOME\.biu\config.json"
if (!(Test-Path -LiteralPath $biuConfig)) {
    [System.IO.File]::Copy((Resolve-Path -LiteralPath $biuProfile).Path, $biuConfig, $false)
}
& "$HOME\.biu\bin\biu.exe" --help
```

可以把 `~/.biu/bin` 加入 PATH 以使用短命令。Agent 使用专用技能目录时，按该工具的方式安装 [biu Skill](skills/biu/SKILL.md)。

### 从 v1.0.0 升级到 v1.1.0

等当前任务结束后，备份已安装的可执行文件，再用新版安装包中对应平台的可执行文件替换。沿用原有 `BIU_HOME`、配置、任务记录和已安装的 Skill，当前聊天可继续使用。

用替换后的可执行文件运行 `biu web`，确认看板能打开并显示已有任务。需要回退时，按 `Ctrl+C` 退出看板，再恢复备份的可执行文件。回退无法找回已删除的任务记录。

## 在聊天里使用

在目标项目开聊天，发送「biu，给节点加失败重试」，或显式选择 biu Skill 后提出需求。每个聊天启用一次。技能未加载时，请按 [Skill 的平台说明](skills/biu/SKILL.md#启用)手动运行 `router-rules`。

| 接着说 | Router 会做什么 |
| --- | --- |
| 再加个退避策略。 | 新建任务。有 `resume_task` 时优先续接原实现会话，保留原任务的完成状态与证据。 |
| 刚才怎么验证的？ | 用已有结果和日志回答，保持原任务状态。 |
| 请独立复核一次。 | 新建只读任务和会话，按原始需求和验收标准独立取证。 |
| 重试没生效，请修一下。 | 提供可复现的缺陷证据后重开原任务，在同一个任务号下增加一轮，优先续接原实现会话。 |
| 停一下。 | 停止当前任务及已跟踪的子进程，保留日志和已写文件。 |

只想调研或看方案时派只读任务，明确要修改时直接派写任务，由 Worker 自测。用户要求、项目约定或关键疑点需要独立证据时安排复核。每次派工至多启动一次 Worker，失败直接报告。Worker 返回有效结果后，Router 对照原要求和验收标准核实证据，核实通过就标记完成并交付。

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
        R->>B: run 新建任务，或 reopen 重开原任务一轮
        B->>W: 启动或续接会话
        W-->>B: 返回结果和证据
        B-->>R: succeeded、轮次、结果和日志
        opt 需要独立复核
            R->>B: 创建只读复核任务
            B->>V: 让独立会话取证
            V-->>B: 返回复核证据
            B-->>R: 提供复核结果和日志
        end
        opt 已授权修复且缺陷可复现
            R->>B: reopen 原实现任务，附复现步骤和证据
            B->>W: 优先续接实现会话修复并自测
            W-->>B: 返回新证据
            B-->>R: 提供返工结果和日志
        end
        alt 证据通过验收
            R->>B: complete 当前轮次
            R-->>U: 交付
        else 证据不足或执行失败
            R-->>U: 报告具体缺口或错误
        end
    end
```

## 选择 Worker

默认配置为 `~/.biu/config.json`。设置 `BIU_HOME` 可切换任务目录，优先读取其中的配置，再回退到默认配置。设置 `BIU_CONFIG` 可明确指定配置文件。任务目录应放在业务工作区之外。

新任务未点名时，`--readonly` 和 `--write` 分别使用可选的 `default_readonly_worker` 和 `default_write_worker`。对应字段未设置或为空时使用 `default_worker`。用户点名时优先使用指定条目。续接和重开沿用原 Worker。

随包示例均启用 `supports_resume`。Codex 和 TRAE CLI 可在 `command` 中显式指定供应商、模型和思考强度。

原生只读任务依赖所配置的 CLI 执行只读权限。请使用你信任的 CLI 和包装脚本。各平台的路径要求和只读保护见 [Worker 接入指南](WORKERS.md#配置格式)。

兼容的 Worker 可按配置续接，省略 `supports_resume` 或填 `false` 时每次开新会话。续接限同范围、同模式，首次独立复核开新的只读会话。

- [Codex 示例](profiles/codex/config.json)使用 PATH 中的 `codex`。核对实际程序时，macOS 或 Linux 用 `command -v codex`，Windows 用 `Get-Command codex -CommandType Application`。也可以将 `command` 的第一项改为绝对路径，例如 Windows 上的 `"C:/Tools/codex.exe"`。
- [TRAE CLI 示例](profiles/traecli/config.json)使用 PATH 中的 `traecli`。使用前请确认 CLI 已登录。
- [dsh 示例](profiles/dsh/config.json)使用 PATH 中的 `dsh`，沿用本机 `DSH_HOME`。macOS 可使用 dsh 原生只读沙箱，Linux 和 Windows 的 dsh 仅用于写任务。默认路由和自定义供应商的配置见 [dsh headless](WORKERS.md#dsh-headless)。

各平台的只读保护、模型配置和手动派工见 [Worker 接入指南](WORKERS.md)。

### 配置多个 Worker

这份配置默认沿用本机 Codex 设置，为 TRAE CLI 指定模型和思考强度，并提供可选的 `dsh-magpie-worker`。使用该条目前需[配置基于 headless 的 `magpie` profile](WORKERS.md#dsh-headless)，模型由该 profile 选择。已有配置时，把要用的条目合并到现有 `workers` 数组。每个 `name` 必须唯一，同名的默认和自定义示例可选其一，或为需要并存的条目改名。

```json
{
  "default_worker": "codex-worker",
  "workers": [
    {
      "name": "codex-worker",
      "supports_resume": true,
      "command": ["codex", "exec", "--skip-git-repo-check", "-s", "{sandbox}", "-"]
    },
    {
      "name": "traecli-worker",
      "supports_resume": true,
      "command": [
        "traecli", "exec", "--skip-git-repo-check",
        "-m", "deepseek-v4.1-flash-1214",
        "-c", "model_reasoning_effort=\"max\"",
        "-s", "{sandbox}", "-"
      ]
    },
    {
      "name": "dsh-magpie-worker",
      "supports_resume": true,
      "command": [
        "dsh", "--profile", "magpie",
        "--permission-mode", "{sandbox}", "--approval-policy", "never", "-"
      ]
    }
  ]
}
```

把 `default_worker` 改为 `traecli-worker` 即可切换默认 Worker。也可以在聊天中说「这次用 `traecli-worker` 核对安装说明」，仅本次使用指定的已配置 Worker。

在上面配置的顶层加入以下两个字段，可默认用 Codex 做只读任务，用 TRAE CLI 做读写任务。保留 `default_worker` 作为对应模式未指定默认 Worker 时的回退。

```json
{
  "default_readonly_worker": "codex-worker",
  "default_write_worker": "traecli-worker"
}
```

在解压目录或源码目录可以 [临时指定示例配置试跑一次只读任务](WORKERS.md#试跑-trae-cli)。

### 同一个 CLI 配置多个 Worker

TRAE CLI 只需安装一次。下面是一份可直接复制的 `config.json`，用不同的 `name` 区分两套模型设置。不点名时使用 `trae-fast-worker`。想用另一个，可以说「用 `trae-pro-worker` 重新评估一下方案」。模型和思考强度的可用值取决于账号和 CLI。切换到另一个 Worker 后，需要新开会话，无法直接续接原 Worker 的会话。

```json
{
  "default_worker": "trae-fast-worker",
  "workers": [
    {
      "name": "trae-fast-worker",
      "supports_resume": true,
      "command": [
        "traecli", "exec", "--skip-git-repo-check",
        "-m", "deepseek-v4.1-flash-1214",
        "-c", "model_reasoning_effort=\"medium\"",
        "-s", "{sandbox}", "-"
      ]
    },
    {
      "name": "trae-pro-worker",
      "supports_resume": true,
      "command": [
        "traecli", "exec", "--skip-git-repo-check",
        "-m", "gpt-6.2-sol",
        "-c", "model_reasoning_effort=\"high\"",
        "-s", "{sandbox}", "-"
      ]
    }
  ]
}
```

## 任务与日志

用 `biu status ID` 查看当前 `round`、结果、日志位置和可用的 `resume_task`。`succeeded` 表示 Worker 返回有效结果，`completed` 表示 Router 已核实当前轮次的证据并确认交付。首轮从 `1` 开始，重开只增加该任务的轮次。`log_dir` 指向当前轮日志，历史结果和日志仍可查。

同一 `BIU_HOME` 内，两个写任务使用同一 worktree 或目录范围重叠时，后发起的任务会报并发冲突。只读任务可以和其他任务并行，直接读取实时文件，可能看到尚未完成的写入。依赖写入结果的复核或验收应等相关写任务结束后再启动。

用 `biu stop ID` 停止任务和已跟踪的子进程。用 `biu delete ID` 清理已结束且进程已退出的任务记录和日志。日志可能包含源码，分享前请脱敏。

```mermaid
stateDiagram-v2
    [*] --> running
    running --> succeeded: Worker 返回有效结果
    running --> failed: 执行或交付失败
    running --> stopped: 停止任务
    succeeded --> completed: Router 核实证据，complete
    succeeded --> running: 原交付返工，reopen 新一轮
    completed --> running: 原交付返工，reopen 新一轮
    failed --> running: reopen --fresh 新一轮
    stopped --> running: reopen --fresh 新一轮
```

## 卸载

在启动任务时使用的 `BIU_HOME` 中确认任务已结束。若任务仍在运行，可用 `biu stop ID` 停止。然后移除程序和 Skill。

macOS 或 Linux

```sh
if [ -L "$HOME/.local/bin/biu" ] && [ "$HOME/.local/bin/biu" -ef "$HOME/.biu/bin/biu" ]; then
  rm -f "$HOME/.local/bin/biu"
fi
rm -f "$HOME/.biu/bin/biu" "$HOME/.agents/skills/biu/SKILL.md"
```

Windows PowerShell

```powershell
Remove-Item -LiteralPath "$HOME\.biu\bin\biu.exe", "$HOME\.agents\skills\biu\SKILL.md"
```

移除安装时手动添加的 PATH 条目。配置和任务记录可按需保留。要清理时，核对 `BIU_HOME` 或默认数据目录中的实际内容后删除。Worker 原生会话由相应的 CLI 管理。

自动回归和真实聊天验收见 [TESTING.md](TESTING.md)。

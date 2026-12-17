# biu

biu 把聊天里的任务交给本机 Agent CLI。当前对话里的 Agent 是 **Router**，负责理解需求、派工、跟进和交付。**Worker** 在本轮授权范围内读源码、改代码、跑测试，并交回证据。任务有自己的编号，每一轮都有结果和日志。

任务生命周期、续接和权限边界见[设计说明](DESIGN.md)。

## 安装

构建目标为 Linux amd64/arm64、macOS arm64 和 Windows amd64。CI 为这四个目标配置了原生 runner，用模拟 Worker 回归 biu，并做静态检查和打包。各目标的实际运行状态见 [GitHub Actions](https://github.com/vegetablebird6/biu/actions/workflows/ci.yml)。真实 Codex 和 TRAE CLI 联调在 macOS arm64 上验证，其他环境可按[真实 CLI 验收步骤](TESTING.md#真实聊天检查点)检查。

安装前先选好并登录本机的 Worker CLI。从[最新版本](https://github.com/vegetablebird6/biu/releases/latest)下载对应平台的安装包，解压后按[手动安装](#手动安装)操作。也可以使用 [CI 构建包](TESTING.md#打包)或从源码构建。源码构建需要 Go，macOS 还需要 C 工具链。

### 让 Agent 安装

把下面这段发给能使用本机终端的 Agent。想使用其他 Worker 或显式指定模型，可以把提示词中的配置路径换成[配置选择表](#选择-worker-配置)里的一项。

```text
请按公开仓库 https://github.com/vegetablebird6/biu 的 README 安装 biu CLI 和 Skill。
有对应平台的二进制包就用二进制包，否则从源码构建。保留已有配置。
首次安装使用 profiles/codex/config.json，按所选配置使用 Worker 和模型设置。用原生只读沙箱试跑。
先确认 Worker CLI 的本机实际可执行文件和登录状态，再用一次只读任务检查随包 README.md 中列出的构建目标。
用 status 核对任务号和实测结果。缺少访问权限时报告卡点。
```

### 选择 Worker 配置

首次安装从四份配置中任选一份。推荐 Codex 的 `config.json`，安装命令也默认选它。选用 `custom.json` 时，按账号可用的模型和思考强度调整示例值。

| Worker | 沿用本机 CLI 设置 | 显式指定模型和思考强度 |
| --- | --- | --- |
| `codex-worker` | [profiles/codex/config.json](profiles/codex/config.json) | [profiles/codex/custom.json](profiles/codex/custom.json)，`gpt-6.2-sol`，`high` |
| `traecli-worker` | [profiles/traecli/config.json](profiles/traecli/config.json) | [profiles/traecli/custom.json](profiles/traecli/custom.json)，`deepseek-v4.1-flash-1214`，`high` |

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

可以把 `~/.biu/bin` 加入 PATH 以使用短命令。Agent 使用专用技能目录时，按该工具的方式安装 [biu Skill](skills/biu/SKILL.md)。升级前先按[旧配置迁移说明](WORKERS.md#迁移旧配置)更新个人配置，再重装二进制和 Skill、开新对话加载规则。重装会保留已有配置。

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

`default_worker` 选择默认的 Worker 条目。四份示例均启用 `supports_resume`。只读和写任务默认沿用 CLI 的供应商、模型和思考强度，可以在 `command` 中显式指定。

原生只读任务由 CLI 沙箱执行。沙箱不可用时任务报错，保持只读授权。macOS 上其他安装路径或 Worker 的系统写保护见 [Worker 接入指南](WORKERS.md#配置格式)。外部工具和扩展可能在原生沙箱之外运行，由用户和 CLI 管理其权限。

兼容的 Worker 可按配置续接，省略 `supports_resume` 或填 `false` 时每次开新会话。续接限同范围、同模式，首次独立复核开新的只读会话。

- [Codex 示例](profiles/codex/config.json)使用 PATH 中的 `codex`。核对实际程序时，macOS 或 Linux 用 `command -v codex`，Windows 用 `Get-Command codex -CommandType Application`。若命中包装脚本或找不到命令，将 `command` 的第一项改为本机原生可执行文件的绝对路径。例如 Windows 可写 `"C:/Tools/codex.exe"`，使用 ChatGPT 桌面版时可填应用包里的 Codex CLI 路径。
- [TRAE CLI 示例](profiles/traecli/config.json)使用 PATH 中的 `traecli`，或在配置中填写本机原生可执行文件路径。使用前请确认 CLI 已登录。

各平台的只读保护、模型配置和手动派工见 [Worker 接入指南](WORKERS.md)。

### 配置多个 Worker

这份配置默认使用本机 Codex CLI 设置，同时为 TRAE CLI 指定模型和思考强度。已有配置时，把要用的条目合并到现有 `workers` 数组，保留其他配置。每个 `name` 必须唯一。两种版本同名，选一种加入，或给需要并存的条目改名。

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
        "-c", "model_reasoning_effort=\"high\"",
        "-s", "{sandbox}", "-"
      ]
    }
  ]
}
```

把 `default_worker` 改为 `traecli-worker` 即可切换默认 Worker。也可以在聊天中说「这次用 `traecli-worker` 核对安装说明」，仅本次使用指定的已配置 Worker。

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

用 `biu stop ID` 停止任务和已跟踪的子进程。用 `biu delete ID` 清理已结束且进程已退出的任务记录和日志。目录重叠且任一任务需要写入时，冲突的调用直接报错。日志可能包含源码，分享前请脱敏。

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

### 本机任务看板

看板内嵌在 `biu`（Windows 为 `biu.exe`）中。安装后运行 `biu web` 即可使用。也可以在可执行文件目录运行 `./biu web`（Windows PowerShell 为 `.\biu.exe web`）。默认打开浏览器。加 `--no-open` 可手动打开终端输出的完整地址。按 `Ctrl+C` 停止看板。

看板读取当前 `BIU_HOME`（默认 `~/.biu`）的任务状态、历史轮次和日志尾部。时间取本地记录的文件时间，部分旧记录没有起止时间。看板通过 `127.0.0.1` 的随机端口提供页面和接口。启动地址含本次运行的访问凭证，日志和任务内容也可能包含敏感信息，请保留在本机。

点击「清理任务」可按更新时间筛选并选中任务，确认后批量删除。只能删除已完成、失败、已停止或受阻的任务。此操作永久删除所选任务的所有轮次和日志，之后无法按任务 ID 查看或重开。任务改过的代码和文件会保留。

直接运行 `go build .` 会使用仓库里的 `internal/webapi/console.zip` 看板快照。要把独立前端项目 `biu-web` 的新版本打进可执行文件，将两个项目放在同一级，在 `../biu-web` 运行 `npm run build`。构建会更新快照，并在 `../biu-web/dist/` 生成本机可执行文件。发布前端更新时，将对应的快照与后端改动一同纳入版本管理。

开发联调时，可在前端目录运行 `npm start`，在本仓库另开终端运行 `go run . serve`，再打开后者输出的完整地址。前端使用其他端口时，给 `serve` 传 `--origin http://127.0.0.1:端口`。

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

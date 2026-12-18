# biu

biu 把聊天里的任务交给本机 Agent CLI。当前对话里的 Agent 是 **Router**，负责理解需求、派工、跟进和交付。**Worker** 在本轮授权范围内读源码、改代码、跑测试，并交回证据。任务有自己的编号，每一轮都有结果和日志。

任务生命周期、续接和权限边界见[设计说明](DESIGN.md)。

## 安装

构建目标为 Linux amd64/arm64、macOS arm64 和 Windows amd64。构建状态见 [GitHub Actions](https://github.com/vegetablebird6/biu/actions/workflows/ci.yml)。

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
| `dsh-worker` | [profiles/dsh/config.json](profiles/dsh/config.json)，默认 headless | [profiles/dsh/custom.json](profiles/dsh/custom.json)，`dsh-magpie-worker`，使用 `magpie` profile |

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

### 升级

等在途任务结束并退出看板，备份已安装的可执行文件和 Skill。按[手动安装](#手动安装)用新版安装包更新两者，沿用原有的 `BIU_HOME`、配置和任务记录。

用新安装的可执行文件运行 `--help` 和 `web`，确认命令可用并能在看板打开已有任务。需要回退时，退出看板并恢复备份的可执行文件和 Skill。

## 选择 Worker

默认配置为 `~/.biu/config.json`。设置 `BIU_HOME` 可切换任务目录，优先读取其中的配置，再回退到默认配置。设置 `BIU_CONFIG` 可明确指定配置文件。任务目录应放在业务工作区之外。

新开会话且未点名时，`--readonly` 和 `--write` 分别使用可选的 `default_readonly_worker` 和 `default_write_worker`。对应字段未设置或为空时使用 `default_worker`。用户点名时使用指定条目。续接和重开沿用原 Worker。

请选择可信的 CLI 和包装脚本，并确认它们支持本机所需的执行模式。平台要求、模型设置和手动派工见 [Worker 接入指南](WORKERS.md)。

### 配置多个 Worker

这份配置默认用 Codex 做只读任务，用 TRAE CLI 做读写任务。Codex 沿用本机设置，TRAE CLI 使用示例中的模型和思考强度。使用可选的 `dsh-magpie-worker` 前，先[配置 `magpie` profile](WORKERS.md#dsh-headless)。

已有配置时，合并需要的 `workers` 条目，把顶层的 `default_readonly_worker` 和 `default_write_worker` 设为对应的 Worker 名称，并保留 `default_worker`。Worker 名称必须唯一。

```json
{
  "default_worker": "codex-worker",
  "default_readonly_worker": "codex-worker",
  "default_write_worker": "traecli-worker",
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

在聊天中说「这次用 `traecli-worker` 核对安装说明」，本次新任务就按点名选择。也可以[临时指定示例配置试跑一次只读任务](WORKERS.md#试跑-trae-cli)。

### 同一个 CLI 配置多个 Worker

两项 Worker 共用同一个 TRAE CLI，各自指定模型和思考强度。默认使用 `trae-fast-worker`。想用另一项时，可以说「用 `trae-pro-worker` 重新评估一下方案」，另开会话。请按账号可用的模型和思考强度调整示例。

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

## 在聊天里使用

在目标项目开聊天，发送「biu，给节点加失败重试」，或显式选择 biu Skill 后提出需求。每个聊天启用一次。技能未加载时，请按 [Skill 的平台说明](skills/biu/SKILL.md#启用)手动运行 `router-rules`。

同一个聊天中，Router 按只读调查、读写和独立复核分别复用 Worker 会话。项目、目录、权限和 Worker 兼容时，即使换个主题也可接着用原会话。新增要求会有自己的任务号和交付记录。下表每行是独立示例。

| 接着说 | Router 会做什么 |
| --- | --- |
| 给日志加上请求 ID。 | 新建读写任务，优先从最新兼容的读写任务续接。 |
| 刚才怎么验证的？ | 用已有结果和日志回答，保持原任务状态。 |
| 请独立复核一次。 | 新建只读任务和会话，按原始需求和验收标准独立取证。 |
| 重试没生效，请修一下。 | 提供可复现的缺陷证据后重开原任务，在同一个任务号下增加一轮，优先续接原实现会话。 |
| 请复验修复结果。 | 新建只读任务，优先续接原复核会话。 |
| 停一下。 | 停止当前任务及已跟踪的子进程，保留日志和已写文件。 |

## 任务与日志

用 `biu status ID` 查看当前轮次、结果和日志位置。`succeeded` 表示 Worker 调用成功并收到非空最终回复，`completed` 表示 Router 已核实证据并确认交付。日志可能包含源码，分享前请脱敏。

用 `biu stop ID` 停止任务及已跟踪的子进程。确认任务已结束且进程已退出后，可用 `biu delete ID` 删除任务记录和日志。

### 本机任务看板

运行 `biu web` 打开浏览器。若尚未加入 PATH，可在可执行文件所在目录运行 `./biu web`（Windows PowerShell 为 `.\biu.exe web`）。加 `--no-open` 可手动打开终端中的完整地址，按 `Ctrl+C` 停止看板。启动地址含访问凭证，请保留在本机。

看板可查看当前 `BIU_HOME`（默认 `~/.biu`）的任务列表、历轮结果和日志尾部。已完成、失败、已停止和受阻的任务可清理。用「清理任务」按更新时间筛选，勾选后确认。勾选后若任务的状态、轮次或更新时间变化，清理会报告冲突，刷新核对后可重新勾选。

删除会永久移除所选任务的所有轮次和日志，之后无法按任务 ID 查看或重开。任务改过的代码和文件会保留。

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

# biu

biu 把一个聊天里的需求交给本机 Agent CLI 执行。你只需在同一个聊天里提需求、补充或追问。当前聊天里的 Agent 是 **Router**，负责派工、跟进和交付。**Worker** 按本轮授权读源码、改代码、跑测试，并交回证据。biu 为每次派工记录任务号、结果和日志。

## 快速安装

### 让 Agent 帮你安装

把这段发给能使用本机终端的 Agent。

```text
请按公开仓库的 README 安装 biu CLI 和 Skill。
https://github.com/vegetablebird6/biu
保留已有配置。首次安装时，默认 Worker 用 Codex。
确认终端可用的 biu 路径，再用只读任务检查该仓库的 go.mod。
查 status 后告诉我任务号、实测结果和遇到的错误。
若缺少 Worker 登录或权限，请说明卡点，不要索要密钥或自行更改权限。
```

想用其他 Worker，只需把提示词里的 `Codex` 换成工具名和模型，例如 `TRAE CLI（DeepSeek V4.1 Flash 1214）`。[TRAE CLI 配置示例](profiles/traecli/config.json)

### 手动安装

需要 macOS、Git、Go 1.22 或更新版本、Xcode Command Line Tools，以及已安装并登录的 Worker CLI。

```sh
git clone https://github.com/vegetablebird6/biu.git && cd biu
```

在 biu 源码目录执行以下命令。首次安装默认使用 [Codex 配置示例](profiles/codex/config.json)。想用 [TRAE CLI 配置示例](profiles/traecli/config.json)，将下面的 `biu_profile` 设为 `profiles/traecli/config.json`。已有配置会保留。

```sh
(
  set -e
  biu_profile=profiles/codex/config.json
  test -f "$biu_profile"
  mkdir -p "$HOME/.biu/bin" "$HOME/.agents/skills/biu"
  CGO_ENABLED=1 go build -o "$HOME/.biu/bin/biu" .
  if [ ! -e "$HOME/.biu/config.json" ] && [ ! -L "$HOME/.biu/config.json" ]; then
    cp -n "$biu_profile" "$HOME/.biu/config.json"
  fi
  install -m 0644 skills/biu/SKILL.md "$HOME/.agents/skills/biu/SKILL.md"
  "$HOME/.biu/bin/biu" --help
)
```

终端也可用短命令 `biu`。在当前终端运行以下命令即可。要在之后打开的 zsh 终端也生效，把同一段加入 `~/.zshrc`，或放入你现用的 zsh 启动文件。已有该路径时不会重复添加。

```sh
case ":$PATH:" in
  *":$HOME/.biu/bin:"*) ;;
  *) export PATH="$HOME/.biu/bin:$PATH" ;;
esac
```

## 在聊天里使用

在要处理的业务项目中新开聊天，发送「biu，给导入工具加一条校验，缺少必填列时指出列名」。也可以显式选择 biu 技能，再说需求。每个聊天启用一次，后续直接对话。

| 接着说 | Router 会做什么 |
| --- | --- |
| 再补一下，一次列出所有缺失的列。 | 另记一轮任务。同主题、范围相同且 Worker 可续接时，优先回到原实现会话。 |
| 刚才怎么验证的？ | 用已有结果和日志回答。 |
| 请独立复核一次。 | 开一个新的只读会话，让它按原始需求和验收标准独立取证。 |
| 把复核发现的问题修一下。 | 带上复现步骤、预期和实际结果，优先把修复交回原实现会话。 |
| 停一下。 | 停止当前任务及已跟踪的子进程，保留日志和已写文件。 |

也可以从只读需求开始，例如「biu，看看这三个仓库哪个适合继续改」。提供仓库目录后，Router 会让只读 Worker 在一次派工中比较它们。新会话使用默认 Worker。想指定已配置的 Worker 时，可以说「这次用 `traecli-worker` 核对安装说明」。

## 运行原理

查新证据、实现、测试和返工由 Worker 执行。Router 可以用现有证据直接回答。用户要求、项目约定或关键疑点需要独立证据时，Router 才安排独立复核。每次派工只启动一次 Worker，失败时报告原始错误和已有日志，不自动重试。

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

## 配置 Router 和 Worker

**Router** 可以是任何能运行本机终端命令并遵循 Router 规则的 Agent。直接在业务项目中开聊天，无需把 biu 源码加入项目工作区。如果工具会发现 `~/.agents/skills`，可以直接选用已安装的 biu 技能。如果工具使用自己的技能目录，按它的方式安装 [biu 技能](skills/biu/SKILL.md)，或在新聊天请 Agent 运行以下命令并遵循输出。看到「本对话已选用 biu」和调用前缀后，就可以提出需求。

```sh
"$HOME/.biu/bin/biu" router-rules
```

Router 规则内嵌在 biu 二进制中。升级时从更新后的源码重跑[手动安装](#手动安装)，保留已有配置，再开新聊天加载规则。

**Worker** 由配置文件决定。默认读取 `~/.biu/config.json`。设置 `BIU_HOME` 时，优先使用其中的 `config.json`，文件缺失时仍读默认配置。也可以通过 `BIU_CONFIG` 指定配置文件。让 Router 和终端使用同一个 `BIU_HOME`，就能看到同一批任务。数据目录应放在业务工作区之外。

配置中 Worker 的 `name` 用于点名和设置 `default_worker`，例如 `codex-worker` 或 `traecli-worker`。使用已有配置时，以里面的名称为准。

`command` 的第一项是 CLI 可执行文件。用 `command -v codex` 或 `command -v traecli` 查找命令，绝对路径可用 `test -x` 检查。Codex 示例指向 ChatGPT 桌面应用内的 CLI，其他安装方式可将第一项改为本机实际路径。模型由 CLI 配置或 `command` 中的模型参数选择。

只读任务可指定多个目录取证，写任务在指定项目或 worktree 中修改和自测。Codex 示例配置了 `session: codex` 协议来续接原生会话。用桌面版内置 Codex 跑只读任务时，biu 会让 CLI 忽略用户配置。其他路径的只读 Worker 受 macOS 写保护限制。模型、权限参数、自定义 Worker 和手动派工见 [Worker 接入指南](WORKERS.md)。

### 用 TRAE CLI 作 Worker

[TRAE CLI 配置示例](profiles/traecli/config.json) 使用 DeepSeek V4.1 Flash 1214。先完成 TRAE CLI 登录，用 `command -v traecli` 确认能在 `PATH` 中找到它，再用 `traecli models --json` 确认可用模型包含 `deepseek-v4.1-flash-1214`。

安装 biu 后，在源码目录执行下面的只读任务。`BIU_CONFIG` 只对这次派发生效。`--wait` 等待完成，成功时派发命令只输出任务号，再用 `status` 查看结果。

```sh
biu_task=$(
  printf '%s\n' '{"goal":"读取 go.mod，报告模块名和声明的 Go 版本，并指出依据所在行"}' |
    BIU_CONFIG="$PWD/profiles/traecli/config.json" "$HOME/.biu/bin/biu" --wait run --readonly
) && "$HOME/.biu/bin/biu" status "$biu_task"
```

预期看到 `status` 为 `succeeded`、`worker` 为 `traecli-worker`，结果指出模块名是 `biu`，声明的 Go 版本是 `1.22`。

试跑成功后，如果希望后续默认使用 TRAE CLI，在当前配置的 `workers` 中加入示例的 `traecli-worker` 条目，或按需更新同名条目，再将 `default_worker` 设为 `traecli-worker`。此示例省略了 `session`，每次派工启动新会话。

## 任务、状态与日志

让 Router 给出任务号，或用下面的命令查看任务。把 `task-123456` 换成实际任务号。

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

`status` 提供工作目录、Worker、结果和 `log_dir`。默认任务目录为 `~/.biu/tasks`。`succeeded` 表示 Worker 正常退出并交回有效结果，Router 还会根据证据核对用户的验收标准。

| 要查什么 | 日志文件 |
| --- | --- |
| 本轮需求、范围和续接来源 | `worker.input.json` |
| 启动命令、目录和请求续接的原生会话 ID | `worker.command.json` |
| 结论、证据和未测项 | `worker.stdout.json` |
| 诊断和退出记录 | `worker.stderr.log`、`worker.exit.json` |
| Codex 会话的工具事件和输出 | `worker.events.jsonl` |

日志可能包含原始命令、输出或代码，分享前先脱敏。用 `biu stop ID` 停止任务，用 `biu delete ID` 清理已结束且进程已退出的任务记录和日志。

同一个 `BIU_HOME` 内，只读任务可以并行。同一 worktree 或目录范围重叠的任务中，只要有一方是写任务，biu 就会拒绝后启动的任务，不排队。遇到冲突时，用错误中的任务号查看状态，等原任务结束或在独立 worktree 中工作。

## 常见问题

- **新聊天发了 biu，技能没有触发。** 显式选择 biu 技能，或按[配置 Router 和 Worker](#配置-router-和-worker)手动加载规则。如果加载失败，先看具体错误。
- **Worker 启动失败或找不到模型。** 核对实际读取的配置、`command` 第一项、Worker CLI 登录状态和可用模型。已取得任务号时，用 `status` 查看错误和日志位置。
- **任务发出后终端回收了后台进程。** 手动派工时用 `biu --wait run ...` 在前台等待本次调用，命令见 [Worker 接入指南](WORKERS.md#手动派工)。
- **想继续上一轮或换项目。** 同主题补需求时，Router 会根据原任务记录、当前授权和 Worker 配置判断是否续接。另开聊天，或在旧聊天换项目或修改授权范围时，从新会话派工。

回归命令和真实聊天用例见 [TESTING.md](TESTING.md)。

## 卸载

先等任务结束，或在启动任务时使用的 `BIU_HOME` 中运行 `biu stop ID`。确认相关进程退出后，移除程序和技能，配置与任务历史可继续保存在原处。

```sh
if [ -L "$HOME/.local/bin/biu" ] && [ "$HOME/.local/bin/biu" -ef "$HOME/.biu/bin/biu" ]; then
  rm -f "$HOME/.local/bin/biu"
fi
rm -f "$HOME/.biu/bin/biu" "$HOME/.agents/skills/biu/SKILL.md"
rmdir "$HOME/.agents/skills/biu" 2>/dev/null || true
```

如果在 zsh 启动文件里加入过 PATH 配置，删去对应的那段，再打开新终端。如果还想清理配置和历史，先核对 `~/.biu` 中的内容，再删除确认要清理的文件和目录。设置过 `BIU_HOME` 或 `BIU_CONFIG` 时，按实际位置核对。Codex 原生会话由 Codex 管理。

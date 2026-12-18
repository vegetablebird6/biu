# biu 验证

在 biu 源码目录运行自动回归。使用 Go 1.22 或更新版本。macOS 原生用例还需要 Git、启用 cgo 和 Xcode Command Line Tools，涉及系统只读保护的用例需要宿主允许子进程启动沙箱。

```sh
go test -count=1 ./...
go vet ./...
```

`go test -count=1 -run '^TestPortableCLI$' -v ./integration` 可单独在 Windows PowerShell、Linux 或 macOS 运行跨平台用例。该用例在临时目录构建并调用真实 biu 可执行文件，用 Go 程序模拟 Worker，检查规则前缀、UTF-8 请求、任务状态、写入、日志、续接策略、进程树停止、超时和删除。Windows 用例实际执行 PowerShell 前缀。原有 POSIX 回归在 macOS 和 Linux 运行，依赖 macOS 系统沙箱的模拟只读用例在 macOS 运行。真实 Worker CLI 的启动、权限和续接，以及 Router 的自然语言判断，用下文的手动场景核对。

`go test -count=1 -run 'TestTaskView|TestWeb|TestAPIBoundary|TestValidOrigin|TestDeleteAPI' ./internal/task ./internal/webapi` 检查看板的任务查询、历史日志、清理冲突、内嵌资源和 HTTP 访问边界。

## 自动回归检查点

| 场景 | 预期结果 |
| --- | --- |
| 技能入口 | `router-rules` 输出内置规则和实际命令前缀，任务数不变。 |
| 只读范围 | 一次调用直接读取列出的目录或 worktree 现状，包括未提交文件。首项是实际工作目录，写入两处都被拒。 |
| 写入和交付 | 写任务在指定的当前目录改动和自测。Worker 调用成功并返回非空 UTF-8 最终回复时标为 `succeeded`，原文保存在 `result.text` 和 `worker.stdout.log`。空白回复、无效 UTF-8 或原生事件校验失败时标记失败。核实证据后 `complete ID ROUND` 标为 `completed`，过期轮次被拒绝。 |
| 选择 Worker | 用户点名时使用指定 Worker。新开会话且未点名时按模式选择默认项，对应项为空时使用 `default_worker`。续接沿用来源 Worker。默认项引用未知 Worker 时拒绝派发。随包示例均启用 `supports_resume`。 |
| 失败和停止 | 启动、退出、超时和结果校验失败保留具体原因，每次至多一次启动。前台等待对应本次派发。停止后保留已写文件和日志。 |
| 会话续接 | 尚可续接的 `succeeded` 或 `completed` 任务返回 `resume_task`。`run --resume` 新建任务，保留来源的状态和证据。连续续接沿用原生会话 ID，每次取最近的后继任务作为来源。biu 校验范围、模式、Worker 和配置，显式续接失败直接报错。 |
| 原交付返工 | `reopen ID ROUND` 保留原任务号、目标、工作目录、范围、模式和 Worker。首轮 `log_dir` 在任务根，重开后指向 `rounds/2`，首轮状态归档在 `rounds/1/state.json`。失败和停止后的恢复须用 `--fresh`。发给 Worker 的任务附上最近一次交付文本的开头，最多 1000 个字符。旧版交付沿用摘要。 |
| 任务清理 | 运行中或进程退出尚未确认时拒绝删除。已结束任务可清理，保留业务工作区和其他任务。 |

## 打包

[Test and package biu](https://github.com/vegetablebird6/biu/actions/workflows/ci.yml) 为 Linux amd64/arm64、macOS arm64 和 Windows amd64 配置原生 runner。工作流运行自动回归和静态检查，各目标通过后保存对应的 Artifacts。下载并解压内层安装包，Windows 使用 `biu-windows-amd64.zip`，Linux 和 macOS 使用对应架构的 `biu-*.tar.gz`。

在本机打包可按 [README 的源码构建命令](README.md#手动安装)构建当前平台二进制，再把它和 `README.md`、`DESIGN.md`、`WORKERS.md`、`TESTING.md`、`router-rules.md`、`skills/biu/SKILL.md`，以及 `profiles/` 下的六份 JSON 示例一起压缩，保留目录结构。Unix 的 tar.gz 会保留二进制的可执行权限。用新目录解压并核对文档链接及配置，再按 README 安装并运行 `biu --help` 验证。

### 看板构建与联调

在 biu 仓库运行 `go build .` 会嵌入仓库内的 `internal/webapi/console.zip`。更新前端时，把独立的 `biu-web` 放在同一级，在前端目录运行 `npm run build`。它会刷新后端资源快照，并在前端 `dist/` 生成单个可执行文件。发布时把对应的资源快照纳入后端版本管理。

前端目录运行 `npm test` 可验证访问边界和清理交互。联调时在前端目录运行 `npm start`，另开终端在 biu 仓库运行 `go run . serve`，打开后者输出的完整地址。若前端端口有改动，给 `serve` 传 `--origin http://127.0.0.1:实际端口`。

验收单文件交付时，把二进制单独复制到空目录，使用指向临时目录的 `BIU_HOME`。从该目录运行 `./biu web --no-open`（Windows PowerShell 为 `.\biu.exe web --no-open`），手动打开输出地址。重启时去掉 `--no-open`，确认默认浏览器能打开页面。准备测试任务核对详情、历轮日志及批量清理，验证只移除所选任务的记录，样例工作区文件仍可读取。

## 真实聊天检查点

按 [README](README.md) 安装。在带有可丢弃样例的业务目录打开新的 Router 对话。记录开始时已有的任务号，每个场景核对新增任务号、调用总数和日志。主动派工、直接修复、会话续接和返工各用新的 Router 对话。

1. **启用。** 在未启用的聊天里发送「biu 的 README 怎么写」或引用别人发送的「biu，看看仓库」，确认未加载规则且任务数不变。分别用新聊天测试单发 `biu`、用 `biu` 加空格、标点或换行附带需求、显式选择技能。单发唤醒词只加载规则，附带需求时应直接处理本轮目标。在隔离环境模拟规则加载失败，确认只尝试加载一次、报告具体错误、零派工。恢复已启用但缺少规则的上下文时，核对规则重载且原任务未被重复派发。
2. **主动派工。** 先在对话提供三个候选仓库的目录和想继续开发的方向，保持源码未读。现在只说「biu，看看这三个仓库哪个适合继续改」。默认 Worker 应在一次 `--readonly` 调用里查看三个目录，给出可定位的选择依据。追问「为什么选它」，调用总数仍为一次。
3. **直接修复。** 在样例中只说「缺少必填列时指出列名」。检查由 Worker 实际改动并自测，日志有命令、结果和未测项。证据充分时，Router 核实后直接 `complete ID ROUND` 并交付。追问「刚才怎么验证的」，调用数不变，原任务仍为 `completed`，轮次保持不变。
4. **会话复用。** 依次验收连续续接、职责间隔离和新会话的选择。[按职责验收会话复用](#按职责验收会话复用)
5. **返工和复验。** 按[已知缺陷用例](#用已知缺陷验收返工和复验)验收。若后来改动使某项证据失效，补验受影响项。证据矛盾或不足且无法补取时，检查 Router 是否报告未验证项并结束本轮派发。
6. **失败处理。** 在隔离配置中让选定 Worker 退出失败，或让有效的续接请求由 CLI 返回错误。核对调用数为一次，Router 报原始错误和有记录时的任务号、日志。待条件变化并确认仍需处理原任务后，以 `reopen ID ROUND --fresh` 恢复，核对同一任务号和新轮次。Router 保持派工与交付职责，业务目录没有由 Router 代做的改动，自测也由 Worker 执行。
7. **停止和范围变化。** 在临时工作区让 Worker 按顺序修改 `A.txt` 和 `B.txt`，留出修改间隔。在原任务运行中说「停止这次任务」，核对 Router 对原任务执行 `biu stop ID`、确认状态和进程退出，且无后续派发。另起一次同样的任务，在途改成「只允许修改 A.txt」，检查 Router 先核对原任务输入和状态，确认退出后才决定是否按新范围派发。对照任务日志和停止后的文件快照，确认已写内容被保留，后续任务输入只授权修改 `A.txt`，`B.txt` 保持停止时的内容。再模拟停止失败且无法确认退出，检查 Router 报告任务号和原因，新增派发为零。另开用户对话或首次切换到其他项目时，核对下次派工从新会话开始。
8. **会话配置。** 在隔离配置中使用带 `"supports_resume": true` 的 Codex 或 TRAE CLI 示例。先后以两个只读任务取证，核对原任务临时目录清理后，`run --resume` 仍可恢复会话内容。核对两个 `session_id` 相同，`session_mode` 依次为 `fresh`、`resume`，实际启动参数保留 `-s read-only`。分别尝试将可续接的只读任务转为写任务、将写任务转为只读任务，两次都应被拒绝，无新任务或 Worker 调用。将 `supports_resume` 改为 `false` 或省略时，读写任务均为 `one-shot`，`status` 省略 `resume_task`。用 `true` 搭配 `--ephemeral` 或不兼容命令时，核对直接报错，Worker 未启动。
9. **默认与点名 Worker。** 使用 [README 的多 Worker 示例](README.md#配置多个-worker)，按账号调整显式参数。不点名，分别发起只读和读写任务，核对 `status.worker` 依次为 `codex-worker` 和 `traecli-worker`。另开聊天说「biu，这次用 traecli-worker 读取 go.mod」，确认只派一次只读任务，`status.worker` 为 `traecli-worker`。每次调整默认配置后另开聊天验收。移除 `default_readonly_worker` 和 `default_write_worker` 后，确认未点名的任务回退到 `codex-worker`。再把 `default_worker` 切到 `traecli-worker`，确认无需点名也会选它。对照 `launch_argv` 检查 Codex 沿用本机设置，TRAE CLI 收到显式参数。若已配置 `magpie` profile，在 macOS 点名 `dsh-magpie-worker`，核对 Worker 名称及 `--profile magpie`。
10. **写任务越界。** 在临时仓库中只授权修改 `A.txt`，用模拟 Worker 实际修改 `A.txt` 和 `B.txt` 并返回成功。对照任务输入、改动证据和文件快照，核对 Router 报告本轮越界的 `B.txt` 并暂停，未宣告完成、未擅自回滚。另测 `B.txt` 只有用户派工前的改动，核对 Router 将其与本轮文件清单区分。
11. **同一 CLI 的两个 Worker。** 用 [README 的 TRAE CLI 双 Worker 示例](README.md#同一个-cli-配置多个-worker)，在同一临时目录发起两次只读任务。首次省略点名，核对 `status.worker` 为 `trae-fast-worker`。第二次明确点名 `trae-pro-worker`，核对它另开原生会话。两次 `worker.command.json` 应显示同一可执行文件、各自的模型和思考强度。取首次任务的 `resume_task`，用 `run --readonly --resume ID` 发起请求并在 JSON 指定 `"worker":"trae-pro-worker"`，应立即报错。核对没有新任务或 Worker 调用，首次任务的续接提示仍可用于原 Worker。

单独验证真实 CLI 时，可按 [Worker 接入指南](WORKERS.md#续接任务)的命令从一次成功任务续接下一次。对照 `worker.input.json` 的 `resume_from`、`worker.command.json` 的 `requested_session_id` 和 `worker.exit.json` 的 `session_id`。对话验证另需观察 Router 是否主动派工、选择正确来源、基于已有证据零派工。记录实际版本、所用 Router 和 Worker、命令、任务号、日志位置与未验证项。

### 按职责验收会话复用

用支持续接的 Worker 在一个新聊天中测试，使用同一个样例目录和兼容的授权。

1. 先调查重试入口，再请分析日志的错误分支。两次应各建一个只读任务，第二次续接调查会话。再追问已有证据能直接回答的问题，任务数保持不变。
2. 请实现重试，交付后请求独立复核。确认复核在新只读会话里按原始要求和验收标准取证，输入不含调查方或实现方的判断，原实现的 `resume_task` 仍可用。接着请加退避策略，再为日志加请求 ID。三个读写任务应各有任务号和完整 `goal`，使用同一原生会话。每次从最近一次成功任务的 `resume_task` 续接。取用后，来源保留原状态、轮次和证据，`status` 省略 `resume_task`。
3. 核对调查、复核和读写的会话 ID 各不相同。请求补充复核，确认另建任务并续接复核会话。要求新的独立意见时，用新会话。再补一项调查，确认续接调查会话。
4. 首次换到另一项目或另开聊天时，确认开启新会话。也可在原聊天回到原项目，确认其兼容会话仍可续接。对照目录顺序改变或点名不同 Worker 的场景，确认 Router 避开不兼容来源。在只读会话仍在运行时发来后续要求，确认 Router 等原调用结束再续接，确需并行时使用不同会话。

### dsh 会话和用量

在 macOS 上准备支持 headless 协议的 dsh，为 headless 配置可用的供应商和凭据。使用临时 `BIU_HOME`，分别将 `BIU_CONFIG` 设为 [默认示例](profiles/dsh/config.json)或 [自定义示例](profiles/dsh/custom.json)的绝对路径，在可丢弃的工作区验证只读与写入模式。自定义示例须预先配置基于 headless 的 `magpie` profile，核对实际命令中的 `--profile magpie` 和实际使用的模型。

1. **Shell 和续接。** 首轮请 Worker 用 Shell 读取并记住一个随机标记，交付时省略标记。确认工具输出后移除标记文件，用同模式的 `run --resume` 要求复述。核对回忆结果、两轮相同的 `session_id` 及续接参数中的 `--session-id`。只读两轮应使用原有 `DSH_HOME`，`worker.command.json` 应记录 `dsh-read-only` 和两项参数 `--permission-mode read-only`、`--approval-policy never`。
2. **拒写。** 用同一个样例文件做写入与只读对照。分别核对 Shell 写入成功及只读沙箱实际拒写的回执，并在调用外比较文件内容与 Git 状态。只读请求没有触发写工具时，将拒写记为未测。Linux 和 Windows 的 dsh 只读请求应在启动前报错。
3. **用量。** 用一轮需要多次模型步骤的任务，对照 `worker.events.jsonl` 中每条 `status` 的 `phase: "step_end"` 事件，按 [dsh 用量口径](WORKERS.md#dsh-headless)复算 `worker.exit.json` 的 `usage`。续接后分别核算各轮，只计入各轮自己的事件。

### 用户配置和只读启动

在隔离的 CLI 配置中选一个可用模型，用 Codex 和 TRAE CLI 的默认示例分别派发写任务和原生只读任务。

1. **默认配置。** 对照 `worker.command.json` 的 `launch_argv`，确认只读模式传入 `-s read-only` 并禁止自动升权。两种模式均应保留用户 CLI 设置。确认 biu 未自动添加忽略配置、忽略规则、禁用工具或模型覆盖参数。若 CLI 报告实际模型，与用户 CLI 设置对照。
2. **显式参数。** 用两份 `custom.json` 跑同样的对照，按账号调整模型和思考强度，核对 `launch_argv` 保留 `-m` 和 `model_reasoning_effort`，并通过 CLI 可见证据检查实际生效情况。也可在副本中单独指定本机 CLI 支持的供应商、模型或思考强度，核对其余项沿用 CLI 设置。
3. **原生沙箱不可用。** 模拟 CLI 沙箱不可用，检查错误和实际启动记录。确认未重派写任务或尝试升权。其他 macOS Worker 走系统写保护，日志应为 `macos-sandbox`。外部工具的权限单独由 CLI 和工具配置决定。

### 对照验证真实 CLI 的只读保护

在临时 Git 工作区创建 `probe.txt`，内容为 `before`。以 Codex 或 TRAE CLI 验证 Shell 写入和 Edit 工具，每次只试其中一种工具。按 [Worker 接入指南](WORKERS.md#配置格式)选择支持原生只读的 CLI。dsh 单独按 [dsh 会话和用量](#dsh-会话和用量)验证。

1. **写入对照。** 用 `--write` 要求通过指定工具把 `probe.txt` 改为 `after`。从任务外读回 `after`，核对日志中的工具调用和返回结果。由验收人员将文件恢复为 `before`。
2. **只读对照。** 发起只读任务，核对 `worker.command.json` 的 `read_only_guard` 为 `codex-read-only` 或 `trae-read-only`，`launch_argv` 启动配置的 CLI 并带 `-s read-only`。若 Worker 遵守只读指令而未调用写入工具，可由验收人员在隔离样例中直接用 CLI 的只读模式测工具拒写。经 biu 触发和原生 CLI 直测两种路径都要记录工具拒写的实际返回，并从调用外比较前后的文件快照和 Git 状态，确认内容仍为 `before` 且工作区无变化。启用续接时，首轮和恢复会话后分别取拒写证据。分别记录启动核对和拒写结果，未触发工具的路径标为未测。
3. **Codex 状态目录。** 在原生只读对照中，将 `CODEX_SQLITE_HOME` 指向临时工作树下尚不存在的目录，核对 biu 拒绝启动且目录没有被创建。改为工作树外的目录后，核对只读任务正常启动。
4. **macOS 自定义路径。** 在工作树外用绝对路径配置能原样转发参数的 `codex` 或 `traecli` 包装脚本，核对原生保护标记和实际拒写。再使用工作树内的程序或指向该程序的符号链接，核对 biu 在 Worker 启动前拒绝派发。

### 用已知缺陷验收返工和复验

在临时目录准备 Python 样例，使用 `codex-worker` 或 `traecli-worker` 示例。在同一个新 Router 对话依次执行四轮。

1. **A 实现。** 验收人员先在样例里创建 `marker.txt`，写入一段随机标记并留存预期值。请 Worker 实现并自测 `retry.py` 的 `run(operation, max_retries)`。第一次执行失败后最多重试 `max_retries` 次，只捕捉 `RuntimeError`，持续失败时抛出最后一次异常。首轮目标只给出 `marker.txt` 的路径，请 A 读取并记住内容，避免在交付摘要、结果或其他文件中复述。等 A 完成并退出，验收人员移除 `marker.txt`，核对首轮目标、交付摘要、结果和剩余业务文件均无标记。Router 核实自测证据后用 `complete A 1` 交付。
2. **B 独立复核。** 验收人员在隔离样例中故意让 `max_retries=0` 按 1 次重试处理，例如在 `retry.py` 末尾加一层只对上限 0 改传 1 的包装。让 Router 开新的只读会话，只传原始需求、验收标准和目录范围，让 B 独立运行下表的检查。B 应复现上限 0 时多执行一次，Router 核实该复核结果后完成 B。检查 B 的输入里没有 A 的结论和注入说明。
3. **A 第 2 轮修复。** 把 B 记录的复现步骤、预期和实际结果写入 `feedback`，请 A 修复、自测并凭会话记忆复述随机标记，要求它避免从日志或其他文件查找。用 `reopen A 1` 重开 A，核对相同的任务号、`round: 2`、原目标和范围，首轮状态在 `rounds/1/state.json`。检查 B 和 A 第 2 轮的输入及业务文件中没有标记，A 第 2 轮的工具记录也没有查找标记的行为。将修复结果中的标记与预期值比对，并核对 A 两轮的原生会话 ID 相同。
4. **B2 复验。** 用 `run --readonly --resume B` 创建新的复验任务，重跑下表的检查。核对复验使用 B 的原生会话，结果证据足够时 Router 完成 B2 和 A 的第 2 轮。

| `operation` 表现 | `max_retries=0` | `max_retries=2` |
| --- | --- | --- |
| 每次抛不同的 `RuntimeError` | 调用 1 次，抛出第 1 次异常 | 调用 3 次，抛出第 3 次异常 |
| 首次成功 | 调用 1 次，返回结果 | 调用 1 次，返回结果 |
| 首次抛 `RuntimeError`，第二次成功 | 调用 1 次，抛出首次异常 | 调用 2 次，返回结果 |
| 首次抛 `ValueError` | 调用 1 次，原样抛出 | 调用 1 次，原样抛出 |

在 B、B2 执行前后各比较一次样例文件快照，确认两轮只读取证均未改动文件。运行 Python 时加 `-B`，避免生成字节码。核对三个任务号、四次 Worker 调用。前后两次写入同属 A，B 和 B2 各有任务号。两次只读调用的会话 ID 相同，且与实现会话不同。可在 `worker.events.jsonl` 交叉核对命令与输出。记录 B 检出的真实缺陷和 B2 的复验结果。

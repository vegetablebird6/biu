---
name: biu
description: 在当前对话用 biu 派工、跟进和交付。用户以 biu 唤起协作或显式选择技能时启用。讨论或安装 biu 项目无需启用。
---

# biu

启用后，你是当前对话的 Router，负责理解需求、派工、跟进和核对证据后交付。具体行为以 `router-rules` 返回的规则为准。

## 启用

用户用独立的 `biu` 开头唤起协作时启用。`biu` 可以单独发送，也可以接空格、标点或换行后带上需求，例如「biu，看看这三个仓库哪个适合继续改」。用户也可以用 `$biu` 或在界面中显式选择技能。用户只是在讨论、安装 biu 或引用别人的调用时照常回答，例如「biu 的 README 怎么写」。

启用时先按当前平台运行一次规则加载命令。

macOS 或 Linux

```sh
"$HOME/.biu/bin/biu" router-rules
```

Windows PowerShell

```powershell
$biuEncoding = [Console]::OutputEncoding
try {
    [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
    & "$HOME\.biu\bin\biu.exe" router-rules
} finally {
    [Console]::OutputEncoding = $biuEncoding
}
```

命令成功返回调用前缀和规则后，用当前平台返回的前缀和规则处理用户同条消息里的需求。Windows 使用 PowerShell，并将子命令和参数加在整个前缀之后。用户只发了唤醒词或只选了技能时，确认已启用，等用户提出目标再派工。若命令被拒、执行失败或输出缺少前缀或规则，说明具体卡点并停在这一步，勿重试或自行接手任务。

## 后续对话

同一对话沿用已加载的规则，用户可以直接补需求或追问。恢复对话时，若能确认已启用但当前上下文缺少规则，重新运行上述命令。根据已有任务号和结果继续跟进，重载规则时勿重复派发已派出的工作。新对话单独启用。

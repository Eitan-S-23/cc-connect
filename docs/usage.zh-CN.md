# 使用指南

cc-connect 完整功能使用指南。

## 目录

- [会话管理](#会话管理)
- [权限模式](#权限模式)
- [API Provider 管理](#api-provider-管理)
- [模型选择](#模型选择)
- [工作目录切换（`/dir`、`/cd`）](#工作目录切换dircd)
- [引用查看（`/show`）](#引用查看show)
- [飞书配置 CLI](#飞书配置-cli)
- [微信个人号配置 CLI](#微信个人号配置-cli)
- [Claude Code Router 集成](#claude-code-router-集成)
- [Claude Code PermissionRequest Hooks](#claude-code-permissionrequest-hooks)
- [语音消息（语音转文字）](#语音消息语音转文字)
- [语音回复（文字转语音）](#语音回复文字转语音)
- [图片与文件回传](#图片与文件回传)
- [定时任务 (Cron)](#定时任务-cron)
- [Shell 配置](#shell-配置)
- [用量统计和飞书图表](#用量统计和飞书图表)
- [多机器人中继](#多机器人中继)
- [任务中心和追加指令](#任务中心和追加指令)
- [守护进程模式](#守护进程模式)
- [多工作区模式](#多工作区模式)
- [Web 管理后台（Beta）](#web-管理后台beta)
- [Bridge — 外部适配器接入（Beta）](#bridge--外部适配器接入beta)
- [配置参考](#配置参考)

---

## 会话管理

每个用户拥有独立的会话和完整的对话上下文。通过斜杠命令管理：

| 命令 | 说明 |
|------|------|
| `/new [名称]` | 创建新会话 |
| `/recover [序号\|ID前缀\|名称]` | 保留原始记录和密文，将指定会话的可读上下文迁移至全新 Agent 会话（所有 Agent 支持） |
| `/clean-encrypted [now\|on\|off]` | 清理当前 Codex 线程的全部推理密文；设置自动清理并继续（默认关闭，仅管理员） |
| `/list` | 列出当前项目的会话 |
| `/switch <id>` | 切换到指定会话 |
| `/current` | 查看当前会话 |
| `/queue` | 在飞书或 Lark 卡片里管理自己的普通排队消息 |
| `/history [n]` | 查看最近 n 条消息；单条长度受 `[display].history_max_len` 控制，默认 1000 |
| `/usage` | 查看账号/模型限额使用情况 |
| `/sum [7d]` | 管理员查看用量统计和图表，默认显示今天 |
| `/relay` | 打开协作首页，管理任务、排队指令和绑定 |
| `/provider [...]` | 管理 API Provider |
| `/model [switch <alias>]` | 列出可用模型或按别名切换 |
| `/dir [路径]` | 查看或切换 Agent 工作目录 |
| `/show <引用>` | 按引用查看文件、目录或代码片段 |
| `/allow <工具名>` | 预授权工具 |
| `/reasoning [等级]` | 查看或切换推理强度（Codex）|
| `/speed [standard\|fast\|ultrafast]` | 设置 Codex 下一轮的生成速度 |
| `/fast [on\|off]`、`/ultrafast [on\|off]` | 切换对应速度；重复发送恢复 Standard |
| `/mode [名称]` | 查看或切换权限模式 |
| `/stop` | 停止当前执行 |
| `/help` | 显示可用命令 |

会话中 Agent 请求工具权限时，回复 **允许** / **拒绝** / **允许所有**。

### 会话任务队列

开启交互卡片时，忙碌期间发送的普通消息会收到排队回执。点击回执或发送 `/queue`，
在下拉框选任务，或用独立搜索框查询提示词全文。搜索只筛选显示结果，不改变实际顺序。
上移、下移、置顶、置底可微调，移动时可填目标名次，或选一个任务并指定插在之前或之后。
默认每会话 100 条，配置项为 `[queue]` 下的 `max_depth`。卡片最多展示 100 个选项。

编辑会暂时锁住这条任务。长提示词可分段保存并继续编辑。表单 15 分钟后过期，重新编辑或手动恢复后才能执行。
定时指定北京时间或相对延迟；到点还忙会等待，未到点或暂停的任务不阻塞后续任务。
总次数为 1 至 999（含已执行次数），间隔从每轮结束开始计算，0 表示连续执行。
失败默认暂停剩余次数；运行中取消剩余次数不会中断本轮。
纯文本可确认转为一次 `/ps`，发送成功后移除整项。只有原发送人能管理自己的队列。

队列正文、附件和进度保存在数据目录的 `queues` 下，请保护该目录。退出时未确认的任务不会自动重发。
切换会话不会把任务转交给新会话。撤回原消息可移除排队项。此队列与 `/relay queue`、`/timer` 和 `/cron` 分开管理。

### 恢复会话（所有 Agent）

`/recover` 在所有 Agent 中可用。依次使用专用恢复导出器、原生聊天历史、CC-Connect 为当前聊天保存的记录。专用导出器报告历史损坏、父历史缺失等错误时会明确报错，不会静默换成不完整的导出。普通列表或聊天历史读取失败时，仍可使用有权访问的本地记录，包括没有后端会话 ID 的记录。会提示恢复范围：聊天记录可能不含工具详情、附件和 Agent 内部状态，未保存的内容无法补回。tmux 需要可执行且会启动全新 Agent 的 `init_command`，并设置足够的 `startup_wait_ms`。恢复会创建独立窗口，再次进入仍使用该窗口；窗口丢失后需明确重新恢复。tmux 会话本身不存在时，还需开启 `auto_create`。

Codex 遇到 `invalid_encrypted_content` 时，错误卡片提供「清理加密字段」以保留原线程，也可选择「保留历史并切新会话」或发送 `/recover`。后者会提取可读对话和历史工具结果，并按截止位置读取分页 fork 引用的父历史；使用恢复功能时，原始会话、密文和旧聊天绑定均不修改，不自动执行历史工具调用。

要恢复**其他**会话，有两种方式：

- 在 `/list` 卡片点击「恢复模式」，每一行都会出现「恢复」按钮，选定即从该会话导出可读上下文；卡片底部可返回列表。
- 直接发送 `/recover <序号|ID前缀|名称>`。序号与 `/list` 的编号一致；不带参数时恢复当前会话。

旧卡片上的按钮只作用于它当时绑定的会话；导出期间若已切换会话，本次恢复会被丢弃，不会覆盖新选择。指定目标找不到时会明确提示，不改变当前会话。

下一条消息会携带恢复上下文。点击按钮时不调用模型、不重跑失败任务，因此「准备完成」不代表已验证连通性。待发送上下文支持重启和首次请求失败后保留，成功完成一轮且获得后端会话 ID 后才清除待发送副本，并在本地历史保留可读参考，供后续再次恢复。总大小限制为 128 KiB、单条聊天记录 16 KiB（已有恢复上下文最多保留 64 KiB），优先保留初始需求和近期上下文；截断或历史压缩会明确提示。中转仍可能再次报错；缺失或无法读取历史时不切换当前会话。

### 清理加密历史（Codex）

`/clean-encrypted` 打开两个选项：立即清理和「自动清理并继续」开关。
`/clean-encrypted now [当前线程ID]` 立即清理；`on` / `off` 将自动策略保存到
本项目/机器人，重启后保留。全部控制仅限管理员，遵守禁用命令策略，默认关闭。

清理只关闭对应的受管运行进程，先在有效 Codex home 的 `repair-backups` 目录创建
完整、唯一备份（通常为 `~/.codex/repair-backups`，设置了 `CODEX_HOME` 时跟随它），
再原子删除全部支持的历史推理 `encrypted_content` 字段。保留原生线程 ID、
CC Connect 绑定、可读消息、推理摘要、工具记录和记录字节偏移。删除的是隐藏推理密文，
不是解密；不会清空已保存的可读上下文，也不能补回已丢失或被压缩移除的内容。
备份含原始私密历史，不会自动删除。

开启自动策略后，匹配的错误每个原始轮次最多修复一次，然后向原 Codex 发送准确的
「请继续之前的工作」。平台、机器人、聊天/话题、回复上下文和线程保持不变。
新输入、停止、切换会话或关闭策略会取消待发送的自动续接。心跳、定时、relay 和
setup 轮次不会自动续接；不自动新建会话，也不无限重试。

加密错误会在队列继续发送前冻结后续消息，保留顺序、附件和待处理次数。
修复成功后只恢复因本次错误暂停的消息，用户手动暂停的任务不自动恢复。
自动策略关闭、清理失败或再次报错时，队列持续暂停，直到手动清理成功。
新收到的消息保留在阻塞队列中，不继续撞上旧错误。飞书/Lark 持久化队列及线程阻塞
标记可跨重启保留；其他平台内存队列仍受原有重启限制。
手动清理不重跑失败的原始请求，但会恢复用户已经提交的待处理消息。

忙碌或未安全退出的进程、链接路径、多份同 ID rollout、损坏记录、未知密文字段、
引用父历史或超过 128 MiB 的文件会拒绝清理。非 CC Connect 管理的外部占用需要
单独释放。Windows 使用独占数据句柄；Linux 还检查其他进程的文件描述符；
macOS 依赖文件锁及快照校验。不支持的历史可改用 `/recover`。
本功能独立于 `/autoretry`，清理成功不等于后续 API 请求必然成功。

### 自动重试（所有 Agent）

#### 成功后清理重试

`/queue settings` 打开清理设置；`/queue cleanup on|off` 或
`/autoretry cleanup on|off` 控制独立开关，默认关闭，支持 Codex 和 Claude Code。
现在可结合 CC Connect 实时收到的最终失败结果和原生输入检查点，识别失败的自动
重复请求，不要求 Codex 把 429 原文保存成对话。原请求、手动补充、有效输出、工具、
恢复快照、原线程和原聊天均保留。请求标识和错误标记只作内部记录，不追加到模型
提示词；升级不会凭无归属的旧日志追溯清理历史重试。

一串重试最终成功后集中清理一次，拒绝清理也不反复重跑维护。检查点只读新增尾部；
实际写回前仍核验历史、备份并按原 ID 恢复，不代发工作消息。无关空历史文件不再
阻塞检查，真实父历史引用或不可核验的非空文件仍会阻止原地清理。自动备份预计使
`repair-backups` 目录超过 512 MiB 时跳过清理，不自动删除旧备份腾空间。

发送 `/autoretry` 查看状态，管理员用 `/autoretry on` 或 `/autoretry off` 开关。设置作用于本机器人，重启后保留，各会话分别计数。

只在明确的临时限流错误（例如 HTTP 429 / Too Many Requests）后继续原会话；余额不足、欠费、认证失败、会话损坏等不自动重试。重试前会等待上一轮彻底结束。最多连续重试三次，分别立即、15 秒后、60 秒后，并遵守服务端要求的更长等待时间；有真实输出或工具成功时计数清零。

`/stop`、新消息、切换会话或关闭开关会取消等待中的重试，重启不会补跑。必须已有可用的后端会话 ID；若进程已退出或无法确认上一轮结束，则停止。tmux 还要求输出以明确的错误行开头，且可见终端输出的末尾回到 `prompt_pattern` 匹配的输入提示符；等待结束后会再次确认。普通回答中提到 429、代码示例或暂时没输出，都不会触发自动输入。

Reasonix 的每个 `serve_url` 只有一个当前会话，应为各活跃聊天配置独立的 serve 实例；其 API 不支持按历史 ID 加载会话。恢复会用已记录的上下文开启新的服务端会话，其他聊天不能重置仍在连接中的会话。CC-Connect 重启或服务端事件流断开后，若旧身份无法确认，需要用 `/recover` 重新准备；自动重试要求事件流连续，并收到真正的 `turn_done` 信号。

Codex `/ps` 中途引导要求 app-server 支持 `turn/steer`（codex-cli 0.166.0 或更新版本）。旧版 CLI 会返回方法不支持错误；使用此功能前请升级 Codex CLI。

也可以为项目开启“空闲后自动切换新会话”：

```toml
[[projects]]
name = "demo"
reset_on_idle_mins = 60
```

开启后，如果用户长时间未发消息，下一条普通消息会自动进入一个新的会话；旧会话仍会保留在 `/list` 中，不会被删除。

### 切换模型时保留历史

`/model` 切换模型时保留当前会话——agent 会在新模型下继续对话（不额外消耗 token）。注意模型切换作用于共享的 agent 实例——如果多个平台使用同一个 project，模型变更会影响所有平台。

---

## Codex 速度模式

`/speed` 查看当前选择及菜单；`/speed standard`、`/speed fast`、
`/speed ultrafast` 明确选择档位。`/fast` 和 `/ultrafast` 切换对应档位，
重复发送恢复 Standard；也可以用 `on`、`off` 明确开启、关闭。

Exec 和 App Server 均保留原会话、线程和历史，下一轮新请求生效。
正在执行的 App Server 回合及 `/ps`、`turn/steer` 保持本轮速度。
选择按项目、Agent 类型和工作区分别保存，重启后恢复。未选择时沿用 Codex
自身配置；也可通过 Agent 选项 `speed = "fast"` 设置默认值。
Standard 会明确覆盖原有加速配置。速度档位与模型、推理强度、权限模式独立。

Fast 传递 `priority` 服务档位，Ultrafast 传递 `ultrafast`。
实际支持情况、额度消耗取决于模型、Provider、账号和 CLI 版本；不支持时会
报告原始请求错误，不会静默改用其他档位重试。详见
[Codex 速度说明](https://learn.chatgpt.com/docs/agent-configuration/speed) 和
[Ultrafast API](https://developers.openai.com/api/docs/guides/ultrafast-mode)。

## 权限模式

所有 Agent 支持运行时切换权限模式，通过 `/mode` 命令。

### Claude Code 模式

| 模式 | 配置值 | 行为 |
|------|--------|------|
| 默认 | `default` | 每次工具调用需确认 |
| 接受编辑 | `acceptEdits` / `edit` | 文件编辑自动通过 |
| 自动模式 | `auto` | 由 Claude 自动判断何时需要确认 |
| 计划模式 | `plan` | 只规划不执行 |
| YOLO | `bypassPermissions` / `yolo` | 全部自动通过 |

### Codex 模式

| 模式 | 配置值 | `exec`（默认后端） | `app_server` |
|------|--------|-------------------|--------------|
| 建议 | `suggest` | 只读，无交互审批 | 只读，按需请求审批 |
| 自动编辑 | `auto-edit` | 工作区可写，无审批 | 工作区可写，无审批 |
| 全自动 | `full-auto` | 工作区可写，无审批 | 工作区可写，无审批 |
| YOLO | `yolo` | 跳过审批与沙箱 | 跳过审批与沙箱 |

以上沙箱选项适用于未设置 `permission_profile` 的情况。设置命名权限配置后，所有模式均优先使用该配置的文件系统和网络规则。

### Codex 权限配置

使用 `backend = "app_server"` 时，可通过 `permission_profile` 选择该 Codex 进程配置中的命名权限配置：

```toml
[projects.agent.options]
backend = "app_server"
mode = "suggest"
permission_profile = "chat-workspace"
```

在对应 Codex 配置中定义该配置，例如 `codex_home` 下的 `config.toml`：

```toml
default_permissions = "chat-workspace"

[permissions.chat-workspace.filesystem]
":minimal" = "read"
":workspace_roots" = "read"

[permissions.chat-workspace.network]
enabled = false
```

新建和恢复会话时，该配置替代模式对应的旧式沙箱选项；审批策略仍由模式决定。未设置时保持原有行为。`exec` 后端不支持此选项；Codex 未确认实际使用所选配置时，适配器会拒绝继续使用会话。需要支持命名权限配置及 `activePermissionProfile` 的 Codex 版本，已验证 0.164.0。

`work_dir` 和只读沙箱本身不能将读取范围限制在项目内。选择性读取需要兼容的 Codex 沙箱；Windows 请参考 [MXC 沙箱配置](https://learn.chatgpt.com/docs/windows/windows-sandbox)。权限配置约束本地沙箱工具，不约束独立 MCP 或连接器；获批的权限提升也可能允许额外访问。详见 [官方权限文档](https://learn.chatgpt.com/docs/permissions)。

### macOS 上的 Codex CLI 查找

Codex 适配器按以下顺序选择可执行文件：

1. 项目的 `cmd` 配置（兼容已弃用的 `cli_path` / `command`）。
2. 未配置命令时，读取启动 cc-connect 的进程环境中的 `CODEX_CLI_PATH`。
3. 从该进程的 `PATH` 查找可执行的 `codex`。
4. macOS 下依次查找 `/Applications/ChatGPT.app`、`/Applications/Codex.app`；每个应用优先检查新目录 `Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex`，再检查旧目录 `Contents/Resources/codex`。

PATH 中没有命令或软链接失效时，会继续查找桌面应用。显式命令或 `CODEX_CLI_PATH` 必须有效，否则报错。每次启动 CLI 子进程都会重新查找，以兼容应用更新后的目录变化。Linux、Windows 继续使用配置的命令或 PATH。

`exec`、`app_server`、运行配置读取、技能查询及 `/doctor` 使用同一选择规则。路径包含空格或需要额外参数时，使用数组形式：

```toml
[projects.agent.options]
cmd = ["/path with spaces/codex", "--profile", "work"]
```

此功能通过现有 Codex 适配器运行应用内置 CLI。桌面专有工具和共享会话写锁有独立的适配要求，参见 [桌面后端讨论 #651](https://github.com/chenhg5/cc-connect/issues/651) 和 [会话写锁冲突 #1909](https://github.com/chenhg5/cc-connect/issues/1909)。

### Cursor Agent 模式

| 模式 | 配置值 | 行为 |
|------|--------|------|
| 默认 | `default` | 工具调用前询问 |
| 强制执行 | `force` / `yolo` | 自动批准所有 |
| 规划模式 | `plan` | 只读分析 |
| 问答模式 | `ask` | 问答风格，只读 |

### Gemini CLI 模式

| 模式 | 配置值 | 行为 |
|------|--------|------|
| 默认 | `default` | 每次需确认 |
| 自动编辑 | `auto_edit` / `edit` | 编辑自动通过 |
| 全自动 | `yolo` | 自动批准所有 |
| 规划模式 | `plan` | 只读规划 |

### Qoder CLI / OpenCode / iFlow CLI

| 模式 | 配置值 | 行为 |
|------|--------|------|
| 默认 | `default` | 标准权限 |
| YOLO | `yolo` | 跳过所有检查 |

### 配置示例

```toml
[projects.agent.options]
mode = "default"
# allowed_tools = ["Read", "Grep", "Glob"]
```

运行时切换：
```
/mode          # 查看当前和可用模式
/mode yolo     # 切换到 YOLO 模式
/mode default  # 切回默认
```

---

## API Provider 管理

运行时切换 API Provider，无需重启。

### 配置 Provider

```toml
[projects.agent.options]
work_dir = "/path/to/project"
provider = "anthropic"

[[projects.agent.providers]]
name = "anthropic"
api_key = "sk-ant-xxx"

[[projects.agent.providers]]
name = "relay"
api_key = "sk-xxx"
base_url = "https://api.relay-service.com"
model = "claude-sonnet-4-20250514"

[[projects.agent.providers.models]]
model = "claude-sonnet-4-20250514"
alias = "sonnet"

[[projects.agent.providers.models]]
model = "claude-opus-4-20250514"
alias = "opus"

[[projects.agent.providers.models]]
model = "claude-haiku-3-5-20241022"
alias = "haiku"

# MiniMax — 兼容 OpenAI 接口的 Agent provider，1M 超长上下文
[[projects.agent.providers]]
name = "minimax"
api_key = "your-minimax-api-key"
# 中国区账号可使用 https://api.minimaxi.com/v1
base_url = "https://api.minimax.io/v1"
model = "MiniMax-M2.7"

# Bedrock、Vertex 等
[[projects.agent.providers]]
name = "bedrock"
env = { CLAUDE_CODE_USE_BEDROCK = "1", AWS_PROFILE = "bedrock" }
```

### CLI 命令

```bash
cc-connect provider add --project my-backend --name relay --api-key sk-xxx --base-url https://api.relay.com
cc-connect provider list --project my-backend
cc-connect provider remove --project my-backend --name relay
cc-connect provider import --project my-backend  # 从 cc-switch 导入
```

### 在飞书中分享全部 Provider

发送 `/provider`，卡片中提供“导入”“导出”“强制同步”三个按钮；没有 Provider 时也显示这些入口。“导出”直接发送配置文件，“导入”说明如何转发文件，“强制同步”开启下一次覆盖导入。点击普通“导入”（或单独发送 `/provider import`）会取消本账号在本会话尚未使用的强制同步状态。

在来源项目发送 `/provider export`，机器人会发送 `cc-connect-providers.json` 文件消息。把这条**文件消息直接转发**给目标 CC Connect 项目的机器人，即可自动批量导入，不需要修改项目名、配置内容或补发命令。支持单独转发和合并转发（包括嵌套合并转发）。两端均需安装支持此功能的版本。

导出包含该项目的本地 Provider 和引用的全局 Provider，环境变量占位符会解析为实际值；API Key、URL、模型、模型别名、环境变量、thinking 和 Codex 请求头等配置都会保留。文件包含完整凭据，接收者可使用这些凭据。

普通导入保存为目标项目的本地 Provider。名称已存在，或 API Key 与 URL 都相同的条目会跳过；同批数据内部也去重。URL 比较忽略首尾空白和末尾斜杠，Key 区分大小写。结果逐项列出新增和跳过原因。已有配置和当前激活项不会被替换，重复转发可安全重试。整批校验完成后一次性保存，文件无效或保存失败不会部分导入。

导出和导入均使用项目现有的 `admin_from` 权限，自动识别导入也遵守 `disabled_commands` 和角色命令限制。导入文件不会交给 Agent 或写入对话附件目录。群聊仍遵守原有的 @机器人规则，直接转发到机器人私聊最方便。引用旧文件进行讨论不会触发自动导入。

`/provider import` 可查看转发导入的说明。配置文件总大小上限为 8 MiB。

需要让目标项目的 Provider 与导出文件完全一致时，先在目标项目发送 `/provider import --force`，然后在 **5 分钟内，用同一账号在同一会话**转发文件。也可将此命令与文件一同发送。该次导入会删除目标项目原有的 Provider 及其全局引用，完整替换为文件中的列表；同名条目使用文件中的新设置。不会删除共享的全局定义，也不会改动其他项目。

强制同步保留导出文件中不同名称但相同 Key/URL 的条目；空列表、重名列表和无效文件会整体拒绝。全部校验及保存成功后才刷新运行配置。当前激活项仍在新列表中就保留，否则选择第一项。Agent 会话会重新建立以使用新凭据，本地聊天历史保留。

强制同步仅对一次导入尝试生效，失败也会消耗授权，后续转发恢复普通去重导入。过期后的首次转发会提示重新启用，不会自动导入。可随时发送 `/provider import --cancel` 取消。转发或引用中的文字不会自动启用强制同步。

### 浏览目录

`/dir ls` 显示当前目录的子目录，`/dir ls 2` 打开第二页。飞书卡片底部显示独立的页码信息，下面固定排列四个等宽、同色的单色图标按钮：`⬆︎` 上级目录、`⏮︎` 当前目录首页、`⬅︎` 上一页、`➡︎` 下一页。不可用的按钮保持原位并禁用；上级目录从第一页显示。浏览和翻页不会改变工作目录，点击目录条目的“切换”才会切换 Agent 工作目录。


### 聊天命令

```
/provider                   查看当前 Provider
/provider list              列出所有
/provider add <名称> <key> [url] [model]
/provider remove <名称>
/provider switch <名称>
/provider <名称>            切换快捷方式
```

### 环境变量映射

| Agent | api_key → | base_url → |
|-------|-----------|------------|
| Claude Code | `ANTHROPIC_API_KEY` | `ANTHROPIC_BASE_URL` |
| Codex | `OPENAI_API_KEY` | `OPENAI_BASE_URL` |
| Gemini CLI | `GEMINI_API_KEY` | 使用 `env` 字段 |
| OpenCode | `ANTHROPIC_API_KEY` | 使用 `env` 字段 |
| iFlow CLI | `IFLOW_API_KEY` | `IFLOW_BASE_URL` |

---

## 模型选择

通过 `[[providers.models]]` 为每个 Provider 预配置可选模型列表。每个条目包含 `model`（模型标识符）和可选的 `alias`（别名，显示在 `/model` 中）。

### 配置模型

```toml
[[projects.agent.providers]]
name = "openai"
api_key = "sk-xxx"

[[projects.agent.providers.models]]
model = "gpt-5.3-codex"
alias = "codex"

[[projects.agent.providers.models]]
model = "gpt-5.4"
alias = "gpt"

[[projects.agent.providers.models]]
model = "gpt-5.3-codex-spark"
alias = "spark"
```

### 聊天命令

```
/model              列出可用模型（格式：alias - model）
/model switch <alias>      按别名切换模型
/model switch <name>       按完整名称切换模型
/model <alias>             兼容旧写法，仍然可用
```

配置了 `models` 时，`/model` 直接显示该列表，不发起 API 请求。未配置时，自动从 Provider API 获取或使用内置备选列表。

---

## 工作目录切换（`/dir`、`/cd`）

可直接在聊天中切换 Agent 下一次会话的工作目录。

### 聊天命令

```
/dir                    查看当前工作目录和最近历史
/dir <路径>             切换到指定路径（相对或绝对）
/dir <序号>             按历史序号切换目录
/dir -                  返回上一个目录
/dir help               查看命令用法
/cd <路径>              `/dir <路径>` 的兼容别名
```

### 行为说明

- `/dir` 属于特权命令，使用前需要在 `config.toml` 的 `[[projects]]` 下设置 `admin_from`。
- 不要把 `admin_from` 写到 `[projects.platforms.options]` 里，否则会被忽略。
- 可先发送 `/whoami` 或 `/status` 获取当前 `User ID`，再把这个 ID 填到 `admin_from`。
- 如果是个人单人使用，也可以设置 `admin_from = "*"`，但这会让所有已允许用户都拥有特权命令权限。
- 修改 `config.toml` 后，需要重启 `cc-connect`。
- 目录切换会作用于当前项目的下一次会话。
- 相对路径基于当前 Agent 工作目录解析。
- 目录历史按项目隔离，可通过序号快速切换。
- `/cd` 为兼容保留，建议优先使用 `/dir`。

配置示例：

```toml
[[projects]]
name = "my-project"
admin_from = "ou_xxx"
```

示例：

```text
/dir ../another-repo
/dir 2
/dir -
```

---

## 本地引用展示配置（`[projects.references]`）

可选启用对 Agent 输出中的本地文件 / 目录 / 代码位置引用进行标准化与重渲染，提升在 IM 平台中的可读性。

这是一个 **opt-in** 功能：

- 未配置 `[projects.references]` 时，现有行为保持不变
- 只有命中 `normalize_agents` 和 `render_platforms` 时，才会启用

### 推荐配置

```toml
[projects.references]
normalize_agents = ["all"]
render_platforms = ["all"]
display_path = "relative"
marker_style = "emoji"
enclosure_style = "code"
```

### 字段说明

- `normalize_agents`
  - 控制哪些 Agent 输出参与这套引用处理
  - 当前初始支持：`codex`、`claudecode`、`all`

- `render_platforms`
  - 控制在哪些平台发送前应用展示重写
  - 当前初始支持：`feishu`、`weixin`、`all`

- `display_path`
  - 控制路径主体的显示层级
  - 可选值：`absolute`、`relative`、`basename`、`dirname_basename`、`smart`

- `marker_style`
  - 控制前缀标记样式
  - 可选值：`none`、`ascii`、`emoji`

- `enclosure_style`
  - 控制路径主体的包裹样式
  - 可选值：`none`、`bracket`、`angle`、`fullwidth`、`code`

### 支持的引用输入

当前初始支持识别这些常见形式：

- 绝对路径
- 相对路径
- 文件 / 目录引用
- `path:line`
- `path:line:col`
- `path:start-end`
- `path#L42`
- Markdown 本地文件链接
- Claude 风格的反引号绝对路径引用

### 行为说明

- 只处理 Agent 输出：
  - thinking
  - final response
  - stream preview
  - progress / card 中的 Agent 文本

- 不处理：
  - 系统消息
  - `/workspace`、`/dir`、`/status` 等命令回复
  - raw tool result

- 网页链接会保持原样，不会被本地引用重写逻辑污染

### 推荐默认值说明

当前最推荐的组合是：

- `display_path = "relative"`
- `marker_style = "emoji"`
- `enclosure_style = "code"`

这样通常会得到类似：

- `📄 ui/recovery_contact_form.tsx:11`
- `📁 docs/spec.v1/`

如果不希望使用 emoji，更推荐：

- `display_path = "dirname_basename"`
- `marker_style = "ascii"`
- `enclosure_style = "code"`

---

## 引用查看（`/show`）

可直接基于一个文件 / 目录 / 代码位置引用查看内容，而不必手写 `/shell sed ...`。

### 聊天命令

```text
/show <路径>                  查看文件前 80 行
/show <路径:行号>             查看该行附近上下文
/show <路径:起止行>           查看指定 range
/show <目录路径/>             查看一级目录列表
```

支持的输入形式包括：

- 绝对路径
- 相对路径（相对当前 Agent 工作目录）
- `path:line`
- `path:line:col`
- `path:start-end`
- `path#L42`
- Markdown 本地文件链接，如：
  - `[file.ts](/abs/path/file.ts#L42)`

### 行为说明

- 文件，无位置：
  - 默认显示文件前 80 行
- `path:line` / `path#L42`：
  - 默认显示该位置附近上下文
- `path:start-end`：
  - 默认显示该 range
- 目录：
  - 默认显示一级目录内容

说明：

- `/show` 只解析“纯引用文本”，不解析前端展示层包装后的 `📄 ...` / `[FILE] ...` 这类样式
- `/show` 属于本地文件系统查看命令，与 `/shell`、`/dir` 类似，默认受 `admin_from` 权限控制
- 执行 Shell 命令支持 `!` 快捷前缀：`!ls -la` 等同于 `/shell ls -la`，`! --timeout 300 npm install` 可指定超时时间

示例：

```text
/show ui/recovery_contact_form.tsx
/show svc/recovery_session_reconciler.go:12
/show svc/recovery_session_reconciler_test.go:8-17
/show docs/spec.v1/
```

---

## 飞书配置 CLI

可以直接通过 CLI 完成飞书/Lark 机器人创建或关联，并自动写回 `config.toml`：

```bash
# 推荐：统一入口
cc-connect feishu setup --project my-project
cc-connect feishu setup --project my-project --app cli_xxx:sec_xxx

# 强制模式（一般不需要）
cc-connect feishu new --project my-project
cc-connect feishu bind --project my-project --app cli_xxx:sec_xxx
```

区别说明：
- `setup`：统一入口。没传凭证时等价 `new`，传了 `--app` 时等价 `bind`。
- `new`：强制二维码新建，不接受 `--app`。
- `bind`：强制关联已有机器人，必须提供凭证。

行为说明（通用）：
- `setup` 默认走二维码新建；传入 `--app` 时自动切换到关联已有机器人。
- `--project` 不存在会自动创建。
- 项目存在但没有 `feishu/lark` 平台时会自动补一个平台配置。
- 命令会回填凭证（`app_id` / `app_secret`）；扫码新建场景下飞书通常会预配权限和事件订阅。
- 建议在飞书开放平台再核验一次发布状态与可用范围。
- 运行时平台配置还支持可选 `domain` 覆盖 Feishu/Lark API 域名；这不会改变 `setup/new/bind` 的引导地址。

---

## 微信个人号配置 CLI

个人微信走 **ilink 机器人网关**（HTTP 长轮询，与 OpenClaw `openclaw-weixin` 同类）。可直接用 CLI 扫码登录或绑定已有 Token，并写回 `config.toml`。

**完整图文流程与配置项说明见：[docs/weixin.md](./weixin.md)。**

```bash
# 推荐：终端展示二维码 + URL，微信扫码确认后自动写配置
cc-connect weixin setup --project my-project

# 已有 Bearer Token（例如从 OpenClaw 导出）
cc-connect weixin bind --project my-project --token '<token>'
cc-connect weixin setup --project my-project --token '<token>'

# 强制只走扫码（不接受 --token）
cc-connect weixin new --project my-project
```

区别说明：

- `setup`：未传 `--token` 时走扫码；传了 `--token` 时等同绑定并可选校验。
- `new`：强制扫码。
- `bind`：强制绑定，必须 `--token`。

行为说明：

- `--project` 不存在时会自动创建项目；项目里没有 `weixin` 平台时会自动追加一块 `[[projects.platforms]]`。
- 扫码成功后会写入 `token`，以及网关返回的 `base_url`（若有）、`ilink_bot_id` → `account_id` 等。
- 默认 `--set-allow-from-empty=true`：若 `allow_from` 为空，会用扫码用户的 ilink ID 预填，便于收紧权限。
- 绑定时默认调用 `getUpdates` 校验 Token；可用 `--skip-verify` 跳过。
- 首次使用后请在微信里 **先发一条消息**，以便缓存 `context_token`，否则可能无法回复。

常用参数：`--api-url`、`--cdn-url`、`--timeout`、`--qr-image`、`--route-tag`、`--bot-type`、`--debug`（详见 `cc-connect weixin help` 或 [weixin.md](./weixin.md)）。

---

## Claude Code Router 集成

[Claude Code Router](https://github.com/musistudio/claude-code-router) 可将请求路由到不同模型提供商。

### 安装配置

1. 安装：`npm install -g @musistudio/claude-code-router`

2. 配置 `~/.claude-code-router/config.json`：
```json
{
  "APIKEY": "your-secret-key",
  "Providers": [
    {
      "name": "deepseek",
      "api_base_url": "https://api.deepseek.com/chat/completions",
      "api_key": "sk-xxx",
      "models": ["deepseek-chat", "deepseek-reasoner"],
      "transformer": { "use": ["deepseek"] }
    }
  ],
  "Router": {
    "default": "deepseek,deepseek-chat",
    "think": "deepseek,deepseek-reasoner"
  }
}
```

3. 启动：`ccr start`

4. 配置 cc-connect：
```toml
[projects.agent.options]
router_url = "http://127.0.0.1:3456"
router_api_key = "your-secret-key"
```

---

## Claude Code PermissionRequest Hooks

如果你在 Claude Code 的 `settings.json` 中配置了 [PermissionRequest hooks](https://docs.anthropic.com/en/docs/claude-code/hooks)，cc-connect 会读取并执行它们——匹配的 hook 可以在请求到达消息平台之前自动批准或拒绝。

### 为什么 hook 会被执行两次

cc-connect 使用 `--permission-prompt-tool stdio` 模式启动 Claude Code，这意味着 Claude Code 自身执行 hook 的输出会被丢弃（stdout 被协议占用）。为了让你的 hook 真正生效，cc-connect 会从 `settings.json` 中读取 hook 定义，然后**独立重新执行一次**。

也就是说，每次权限请求你的 hook 命令会被执行**两次**：

1. Claude Code 执行一次（结果丢弃）
2. cc-connect 执行一次（结果生效）

### LLM 类 hook 如何避免重复消耗

如果你的 hook 是规则类的（例如"拒绝 `rm -rf`"），执行两次无所谓。但如果你的 hook 调用了 LLM（如 [ccgate](https://github.com/tak848/ccgate)），第一次执行就是在白白浪费 token。在 hook 开头加上这个判断：

```bash
#!/bin/bash
if [ -n "$CC_CONNECT_PERMISSION_HOOK_SKIP" ]; then
  exit 0  # cc-connect 会在不含此变量的环境下重新执行我们
fi
# ... 你的 hook 逻辑 ...
```

cc-connect 启动 Claude Code 子进程时会在环境中设置 `CC_CONNECT_PERMISSION_HOOK_SKIP=1`。当你的 hook 检测到这个变量时，说明它运行在 Claude Code 内部（结果会被丢弃）——跳过昂贵的逻辑即可。cc-connect 在自己执行 hook 时会剥离这个变量，所以第二次执行会正常运行。

---

## 语音消息（语音转文字）

发送语音消息，自动转文字。

**支持平台：** 飞书、企业微信、Telegram、LINE、Discord、Slack

**前置条件：** OpenAI/Groq API Key，`ffmpeg`

### 配置

```toml
[speech]
enabled = true
provider = "openai"    # 或 "groq"
language = ""          # "zh"、"en" 或留空自动检测

[speech.openai]
api_key = "sk-xxx"

# [speech.groq]
# api_key = "gsk_xxx"
# model = "whisper-large-v3-turbo"
```

### 安装 ffmpeg

```bash
# Ubuntu/Debian
sudo apt install ffmpeg

# macOS
brew install ffmpeg
```

---

## 语音回复（文字转语音）

将 AI 回复合成语音发送。

**支持平台：** 实现音频发送的平台，例如飞书/Lark、钉钉、Telegram、Max、微信。

### 配置

```toml
[tts]
enabled = true
provider = "minimax"     # qwen | openai | minimax | mimo | espeak | pico | edge
voice_id = "Chinese (Mandarin)_Crisp_Girl"
speed = 0.98             # 有效范围取决于 provider；MiniMax 通常支持 0.5-2.0
tts_mode = "voice_only"  # "voice_only" | "always"
max_text_len = 0

[tts.minimax]
api_key = ""             # 可留空，自动回退读取 data_dir/config/minimax.json
base_url = ""            # 可留空，默认 https://api.minimaxi.com
model = "speech-2.8-hd"

[tts.agents.assistant]
voice_id = "Chinese (Mandarin)_Crisp_Girl"
speed = 0.98

[tts.agents.reviewer]
voice_id = "Chinese (Mandarin)_Gentle_Senior"
speed = 0.96
```

### TTS 模式

| 模式 | 行为 |
|------|------|
| `voice_only` | 仅当用户发语音时才语音回复 |
| `always` | 始终语音回复 |

切换：`/tts always` 或 `/tts voice_only`

---

## 图片、文件与语音回传

当 Agent 在本地生成了图片、PDF、日志包、报表等文件，需要把结果直接发回当前聊天时，可以使用 `cc-connect send` 的附件模式。用户明确要求“发语音”时，Agent 也可以用同一个 CLI 走 TTS 合成并发送语音。

**当前支持平台：**
- 飞书
- Telegram

### 什么时候需要先执行 setup

如果当前 Agent 不是“原生 system prompt 注入”类型，升级到包含该功能的版本后，建议先在聊天里执行一次：

```text
/bind setup
```

或者：

```text
/cron setup
```

这两个命令写入的是同一份 cc-connect 指令。执行任意一个即可。这样 Agent 才会知道：
- 普通文本回复直接正常输出
- 生成附件后用 `cc-connect send --image/--file` 回传
- 用户要求语音时用 `cc-connect send --tts` 回传

如果你以前已经执行过 setup，也建议升级后重新执行一次，以刷新到最新指令。

### 配置开关

如果你想禁用 agent 主动回传附件，可以在 `config.toml` 里加入：

```toml
attachment_send = "off"
```

默认值是 `on`。这个开关与 agent 的 `/mode` 独立，只影响 `cc-connect send --image/--file` 这条图片/文件回传路径。TTS 语音回传走 `[tts]` provider 配置，由 TTS 是否可用决定。

### CLI 用法

```bash
cc-connect send --image /absolute/path/to/chart.png
cc-connect send --file /absolute/path/to/report.pdf
cc-connect send --file /absolute/path/to/report.pdf --image /absolute/path/to/chart.png
cc-connect send --tts "你好"
```

说明：
- `--image` 用于图片附件。
- `--file` 用于任意文件附件。
- `--tts` 会合成文本并通过当前 TTS provider 发送语音。
- `--message` 可选，用于先发一段说明文字，再发附件。
- `--image` 和 `--file` 都可以重复多次。
- 建议使用绝对路径，避免 Agent 当前工作目录变化导致找不到文件。
- 如果设置了 `attachment_send = "off"`，图片/文件回传会被拒绝，但普通文本回复仍然正常。
- 批量发送中断时，回执会标出已确认送达、失败、结果未知和尚未尝试的项目。每类参数从 1 开始编号，例如 `--file[2]` 表示第二个文件。先在聊天中核对结果未知的项目，只补发缺失的部分。
- 每个附件默认上限 **50 MiB**。可在 config.toml 用 `max_attachment_size_mb`（单位 MiB）调整，或用环境变量 `CC_MAX_ATTACHMENT_SIZE_MB` 覆盖该值（同样单位 MiB，设置后优先级更高），例如 `CC_MAX_ATTACHMENT_SIZE_MB=100 cc-connect send --file big.bin`。

### 典型场景

1. Agent 生成了截图或图表，需要直接发给用户。
2. Agent 生成了 PDF、Markdown 导出、日志包或补丁文件，需要作为附件交付。
3. Agent 想告诉用户“结果已生成”，同时附上一个或多个文件。
4. 用户自然说“发句 xx 的语音”，不想手输 slash 命令。

### 注意事项

- 这个命令是给“附件和语音回传”用的，不要拿它代替普通文本回复。
- 只能发送本机上 Agent 可访问到的文件。
- 必须存在活跃会话；如果当前项目没有活动聊天上下文，命令会失败。
- 目标平台在投递时还会校验自己的文件大小/类型上限；实际生效的是它与 `max_attachment_size_mb` 中**更小**的那个（通过了 cc-connect 的文件仍可能在投递时被平台拒绝）。

---

## 定时任务 (Cron)

创建自动执行的定时任务。

### 聊天命令

```
/cron                                          列出所有任务
/cron add <分> <时> <日> <月> <周> <任务描述>      创建任务
/cron del <id>                                 删除任务
/cron enable <id>                              启用
/cron disable <id>                             禁用
```

示例：
```
/cron add 0 6 * * * 帮我收集 GitHub trending 并总结
```

### CLI 命令

```bash
cc-connect cron add --cron "0 6 * * *" --prompt "总结 GitHub trending" --desc "每日趋势"
cc-connect cron list
cc-connect cron edit <job-id> <field> <value>   # 可改 cron_expr / prompt / enabled / mute / timeout_mins 等
cc-connect cron exec <job-id>
cc-connect cron del <job-id>
```

使用 `cc-connect cron add` 时，同一项目和聊天中完全相同的请求在 5 分钟内复用首次创建的任务。可指定 `--request-id <标识>` 在任务存续期间重试，重启后也有效。需要创建内容相同的独立任务时使用不同标识。受保护的任务还按授权隔离。同一标识用于不同任务内容时会被拒绝。

可选：`--session-mode new-per-run` 每次触发使用新的 agent 会话（默认 `reuse` 与旧行为一致）。`--timeout-mins N` 设置单次调度最长等待分钟数（`0` 表示不限制；省略为 30 分钟）。

### 自然语言（Claude Code）

> "每天早上6点帮我总结 GitHub trending"

Claude Code 会自动创建定时任务。对依赖记忆文件的其他 Agent，先执行一次 `/cron setup` 或 `/bind setup`，效果相同。

---

## Shell 配置

默认情况下，cc-connect 在 Unix 上使用 `sh`，Windows 上使用 `powershell.exe` 来执行所有 shell 命令（`/shell`、cron exec、hooks 和 webhook exec）。你可以配置使用其他 shell。

### 支持的 Shell

| Shell | 配置值 | 参数标志 |
|-------|--------|---------|
| sh（Unix 默认） | `sh` | `-c` |
| bash | `/bin/bash` | `-c` |
| zsh | `/bin/zsh` | `-c` |
| fish | `/bin/fish` | `-c` |
| cmd（Windows） | `cmd` | `/C` |
| PowerShell（Windows 默认） | `powershell.exe` | `-Command` |
| PowerShell Core | `pwsh` | `-Command` |

参数标志会根据 shell 名称自动检测，无需手动配置。

### 全局配置

在 `config.toml` 顶层设置 `shell`，更改所有项目的默认 shell：

```toml
shell = "/bin/zsh"
```

### 项目级覆盖

为特定项目覆盖 shell：

```toml
[[projects]]
name = "my-project"
shell = "/bin/fish"
```

### Shell Profile

使用 `shell_profile` 在每条 shell 命令前添加初始化脚本。适用于加载 shell profile，使自定义函数、别名和环境变量可用：

```toml
shell = "/bin/zsh"
shell_profile = "source ~/.zshrc"
```

shell profile 和用户命令会用换行符拼接后作为一个整体脚本传给 shell，避免引号转义问题。例如 `/shell echo $MY_VAR` 实际执行的是：

```zsh
source ~/.zshrc
echo $MY_VAR
```

`shell_profile` 同样支持项目级覆盖：

```toml
[[projects]]
name = "my-project"
shell = "/bin/fish"
shell_profile = "source ~/.config/fish/config.fish"
```

### 影响范围

Shell 配置适用于 cc-connect 中所有命令执行路径：

- **`/shell` 命令** — 聊天中的交互式 shell 命令
- **Cron exec 任务** — `[[cron]]` 中 `exec` 字段的定时任务
- **Hooks** — `[[hooks]]` 中 `type = "command"` 的钩子
- **Webhook exec** — webhook 请求中 `exec` 字段的命令

---

## 同类型项目的 Provider 批量管理

实例管理员在私聊打开 /provider，选择一键同步或强制覆盖。默认预选全部可用目标，也可自选项目、按实例全选或跨页选择。确认前先核对实例、项目和数量。普通同步跳过同名或同凭据条目。强制覆盖替换整个列表及引用，可能中断目标正在执行的任务，并清除会话绑定。新建时默认只保存当前项目，也可以把这一项加入同类型项目。编辑时可选择按原地址和密钥匹配的目标。

在接收端 /relay 的实例连接中，单独允许发送方批量导入及覆盖 Provider。仅配对或允许匹配编辑不会授予这项权限。请仅向可信实例授权。离线、未授权或旧版目标需另行处理。每个目标单独提交，遇到状态未知先刷新回执，避免重复覆盖。

## 用量统计和飞书图表

管理员发送 `/sum` 查看今日统计。项目管理员只看到本项目，获实例授权的管理员可以查看同一进程中的项目。
飞书交互卡片有“指标”和“图表”两个下拉菜单。自动模式用环形图展示 Agent 占比，用竖向柱状图展示其他维度的排行或命中率。多天有数据时还会显示每日趋势。默认统计 Token，没有 Token 上报时展示轮次。点击图表可放大查看，文字明细和原有的 `/usage` 仍可使用。

| 指令 | 显示内容 |
| --- | --- |
| `/sum 7d` | 近七天各 Agent 的 Token 占比和每日总量 |
| `/sum 7d view=compare` | 多条折线对比各 Agent 的每日用量 |
| `/sum 30d view=area` | 每日总量面积图，改用 `view=line` 可切换为折线图 |
| `/sum by=project view=stack` | 各项目的 Token 构成堆叠柱状图 |
| `/sum 7d by=model view=pie` | 各模型用量占比饼图，改用 `view=donut` 可切换为环形图 |
| `/sum 7d view=bar` | 各 Agent 用量排行柱状图 |
| `/sum 30d by=project chart=calls` | 各项目的模型调用次数 |
| `/sum month by=provider chart=hit` | 各供应商按输入 Token 加权的缓存命中率 |
| `/sum all by=model chart=turns` | 各模型累计轮次 |
| `/sum today chart=off` | 隐藏图表，保留文字统计 |

排行和多组对比取所选时间范围内的前五组。饼图和环形图将剩余用量合并为“其他”。各组命中率不能相加，因此不提供饼图和环形图。堆叠图仅适用于 Token，先从输入中扣除已上报的缓存读写量，“其余输入”可能包含未上报的缓存用量。

趋势图最多取最近 31 个有记录的日期。日期不连续或只有一天时使用柱状图。缺失值不补零，星号表示部分上报。图表使用本地统计库，不额外向模型发请求。用 `view=auto` 恢复自动选择。

## 多机器人中继

跨平台机器人通信，群聊多机器人协作。

Agent 使用 `cc-connect skills get relay` 及 `delegation`、`permissions` 参考。
当前 Claude 适配器只支持 `--limit full`，即继承原会话的原生权限，
不支持 `--limit readonly` 或 `--limit workspace`。派发前检查目标声明的能力及现有授权，
不要先例行尝试不支持的限权，也不能在拒绝后静默改成 full。
full 不扩大任务授权范围，不绕过原生审批；需要强制限权而目标不支持时应先询问或换目标。
受管 skill 在正常服务组装时安装/更新，仅更新所有权摘要仍匹配的文件；
自定义 skill 保留不覆盖，`skills get` 始终读取当前程序内置的最新版指引。

### 私聊实时协作（实例级开关）

默认关闭，关闭时保持下面的原有群聊 Relay 行为。在任一机器人的飞书私聊发送
`/relay` 打开协作首页。管理员用 `/relay on` 或 `/relay off` 修改开关。
开关覆盖同一 cc-connect 进程的全部机器人，保存后重启仍有效；不跨独立进程或机器同步。
配置 `[relay] live = false` 是初始默认值，聊天中保存的开关优先。

1. 管理员在 B 的私聊发送 `/bind here`，登记 B 的任务收件窗口。
2. 开启 `/relay on` 后，管理员在 A 私聊发送 `/bind <B项目名>`。
3. 让 A 使用 `cc-connect relay send --to <B项目名> --message "任务"` 派发。

B 必须在线且整个项目空闲。任何会话正在执行、等待审批、重试、停止清理，或已有
协作任务接单时，都立即拒绝派发，不打断旧任务、不排队。空闲检查与接单是原子操作。
执行中的 shell 定时任务也计入忙碌状态。cc-connect 之外启动的独立 CLI 进程不在其调度范围内。

接单后，B 在登记窗口的当前会话执行，保留其上下文、工作目录、显示设置和权限策略。
阶段说明、工具进度、权限确认及最终回复使用正常对话流程；可在 B 窗口 `/stop`。
最终结果返回给 A。若 Relay 等待超时，会明确返回“已接单，仍在执行”，B 继续输出；不要重复派发。
等待超时或使用 cc-connect relay send --async 后，主控的原会话空闲时可以接收结果并自动续办。用户停止、切换会话、执行结果未知或权限失效时不会自动续办。任务中可用 relay ask 请求澄清，主控使用 relay answer 回答。支持实时追加的接收方还可使用 relay steer。详情见 relay-tasks.md。

### 任务中心和追加指令

在主控机器人私聊打开 `/relay tasks`，运行中的任务排在历史记录前。选择一个任务的「追加指令」，或通过 `/relay steer` 多选。核对项目、实例和任务编号，输入指令，预览并确认。每个目标都有独立回执。

- 立即追加会尝试把指令送到当前轮次。执行方明确不支持时，可选择排队。
- 排队执行会等原任务成功，再向相同项目派发一项新任务。停止、中断、授权或会话变化会阻止派发。
- 自动选择优先实时追加，仅在明确不支持时排队。等待输入、旧版接收方返回不明确的错误或网络超时都不会自动补发。

`/relay queue` 管理已确认的排队指令，支持暂停、恢复、移到队首、移除和查看结果。同一执行方按顺序处理。已提交的任务从任务中心停止，移除未知回执前请先核实是否已执行。预览表单 15 分钟后失效，重启后需要重新打开。队列保存在本地任务库，重启后核对已提交记录。

`/relay agents` 显示当前绑定和正在执行的任务。长任务、提问和完成状态会更新主控侧的交付卡片。任务详情可回复协作提问、停止子任务或在确认失败后改派其他已绑定项目。改派时请明确输入新的任务要求，原任务的文件不会自动转交。实例连接、项目绑定及使用说明在「协作设置」中。

`/bind` 列出本窗口的实时协作目标，`/bind -<项目名>` 解绑一个，`/bind remove` 清除本窗口的新模式绑定。
新模式绑定与原有群聊绑定分别保存。更换 B 的 `/bind here` 窗口会使指向旧窗口的绑定失效，必须从 A 重新绑定。
修改开关或解绑只影响之后的派发，已接下的任务按原模式完成。
收件登记与绑定均要求管理员；源窗口和目标窗口分别按各自机器人的管理员规则授权。

当前私聊登记支持飞书/Lark；其他平台只有实现私聊身份检查能力后才支持，未知聊天类型会拒绝登记。

### 群聊绑定

```
/bind              查看绑定
/bind claudecode   添加 claudecode 项目
/bind gemini       添加 gemini 项目
/bind -claudecode  移除 claudecode
```

### 机器人间通信

```bash
cc-connect relay send --to gemini "你觉得这个架构怎么样？"
```

---

## 通过链接升级

`/upgrade` 检查更新，`/upgrade confirm` 安装查到的更新。从 beta.16 起，`/upgrade <链接>`（也支持 `/update <链接>`）会直接安装链接指定的版本并请求重启，无需再发送 confirm。支持当前 GitHub 更新仓库的 Release 页面，也支持任意域名的公网 HTTP(S) 安装包直链，包括你自己的服务器、CDN 和镜像站。

```text
/upgrade https://github.com/Eitan-S-23/cc-connect/releases/tag/fork-v1.5.1-beta.16%2Bupgrade-url.2
/upgrade https://mirror.example.com/download?id=archive
```

Release 页面链接会自动选择适合当前系统的安装包。镜像须提供与当前系统和架构匹配的原始发布包；链接可以包含查询参数、重定向，也不必保留标准文件名。更新器从安装包内部识别版本，再通过当前更新仓库的 Release 详情和 SHA-256 校验和验证。这个过程不查询版本列表，因此已发布但尚未出现在列表中的版本也可安装；GitHub 的版本详情和校验和仍需可访问。普通 HTML 网页、被修改的包、未发布版本、降级和重复安装会被拒绝。

该命令要求管理员权限，并沿用现有安装和重启流程。旧版本需要先更新到支持此语法的版本。更多说明见 [fork 更新文档](fork-updates.md)。

## 守护进程模式

后台服务运行。

```bash
cc-connect daemon install --config ~/.cc-connect/config.toml
cc-connect daemon start
cc-connect daemon stop
cc-connect daemon restart
cc-connect daemon status
cc-connect daemon logs [-f]
cc-connect daemon uninstall
```

---

## 多工作区模式

一个 bot 服务多个工作区，每个频道一个独立工作目录。

### 配置

```toml
[[projects]]
name = "my-project"
mode = "multi-workspace"
base_dir = "~/workspaces"

[projects.agent]
type = "claudecode"
```

### 命令

```
/workspace                    查看当前绑定
/workspace bind <名称>        绑定本地文件夹
/workspace init <git-url>     克隆仓库并绑定
/workspace unbind             解除绑定
/workspace list               列出所有绑定
```

### 工作原理

- 频道名 `#project-a` → 自动绑定 `base_dir/project-a/`
- 每个频道有独立的会话和 Agent 状态

---

## Web 管理后台（Beta）

> **状态：Beta。** 此功能自 v1.2.2-beta.5 起可用，UI 和 API 在后续版本中可能调整。

内嵌在二进制中的全功能管理界面，支持项目管理、会话管理、定时任务编辑、全局设置、聊天界面、多语言等。

### 快速启用（聊天命令）

最简单的方式，在聊天中发送：

```
/web setup
```

该命令会自动在 `config.toml` 中启用 **Management API** 和 **Bridge**，生成 token，并返回访问地址。首次启用后需要执行 `/restart` 使配置生效。

启用后，打开返回的地址（默认 `http://localhost:9820`），用显示的 token 登录即可。

### 查看状态

```
/web           # 或 /web status — 查看 Web 管理后台的地址和启用状态
```

### 手动配置

在 `config.toml` 中添加：

```toml
[management]
enabled = true
port = 9820                     # 管理后台监听端口
token = "your-secret-token"     # 登录 token；/web setup 会自动生成
cors_origins = ["*"]            # 允许的 CORS 来源；留空则不设置 CORS 头
```

然后重启 cc-connect。

### 构建选项

Web 前端资源默认编译进二进制。如果想排除（减小约 1MB）：

```bash
make build-noweb
# 或
go build -tags 'no_web' ./cmd/cc-connect
```

使用 `no_web` 构建时，`/web` 命令会提示 Web 管理后台不可用。

### Management API

API 与 Web UI 共用同一端口。基础 URL：`http://<host>:<port>/api/v1`

所有 API 请求需要 `Authorization: Bearer <token>` 请求头。

主要接口：

| 方法 | 路径 | 说明 |
|------|------|------|
| `GET` | `/api/v1/status` | 系统状态（版本、运行时间、已连接平台） |
| `POST` | `/api/v1/restart` | 重启 cc-connect |
| `POST` | `/api/v1/reload` | 重新加载配置 |
| `GET` | `/api/v1/projects` | 项目列表 |
| `GET` | `/api/v1/sessions?project=<name>` | 查询项目的会话列表 |
| `GET` | `/api/v1/cron` | 定时任务列表 |
| `GET` | `/api/v1/settings` | 获取全局设置 |
| `PATCH` | `/api/v1/settings` | 更新全局设置 |

完整 API 参考：[management-api.md](./management-api.md)（[中文版](./management-api.zh-CN.md)）

---

## Bridge — 外部适配器接入（Beta）

> **状态：Beta。** 此功能自 v1.2.2-beta.5 起可用，协议在后续版本中可能调整。

Bridge 提供 WebSocket + REST 服务，让外部适配器（自定义 UI、机器人、脚本等）可以接入 cc-connect —— 发送消息、接收 Agent 事件、管理会话。

### 通过聊天启用

`/web setup` 命令会同时启用 Bridge 和管理后台，无需额外操作。

### 手动配置

在 `config.toml` 中添加：

```toml
[bridge]
enabled = true
port = 9810                     # Bridge 监听端口（与管理后台分开）
token = "your-bridge-secret"    # WebSocket 和 REST 的认证 token
path = "/bridge/ws"             # WebSocket 端点路径
cors_origins = ["*"]            # 允许的 CORS 来源；留空则不设置 CORS
```

然后重启 cc-connect。

### 认证方式

所有 Bridge 连接需要 token 认证，支持三种方式：

- URL 参数：`?token=<bridge-token>`
- 请求头：`Authorization: Bearer <bridge-token>`
- 请求头：`X-Bridge-Token: <bridge-token>`

### WebSocket 接入

连接地址：

```
ws://<host>:<bridge-port>/bridge/ws?token=<bridge-token>
```

WebSocket 支持双向通信 —— 向 Agent 发送消息，并实时接收 Agent 的文本回复、工具调用、权限请求等事件。

### REST API

与 WebSocket 共用同一端口。

| 方法 | 路径 | 说明 |
|------|------|------|
| `GET` | `/bridge/sessions?session_key=...&project=...` | 查询会话列表 |
| `POST` | `/bridge/sessions` | 创建新会话 |
| `GET` | `/bridge/sessions/{id}?session_key=...&project=...` | 获取会话详情及历史 |
| `DELETE` | `/bridge/sessions/{id}?session_key=...&project=...` | 删除会话 |
| `POST` | `/bridge/sessions/switch` | 切换当前活跃会话 |

完整协议参考：[bridge-protocol.md](./bridge-protocol.md)（[中文版](./bridge-protocol.zh-CN.md)）

### 端口汇总

| 服务 | 默认端口 | 配置块 |
|------|---------|--------|
| 管理后台（Web UI + API） | 9820 | `[management]` |
| Bridge（WebSocket + REST） | 9810 | `[bridge]` |

---

## 配置参考

完整配置示例见 [config.example.toml](../config.example.toml)。

### 项目结构

```toml
[[projects]]
name = "my-project"

[projects.agent]
type = "claudecode"  # 或 codex, cursor, gemini, qoder, opencode, iflow

[projects.agent.options]
work_dir = "/path/to/project"
mode = "default"
provider = "anthropic"

[[projects.platforms]]
type = "feishu"  # 或 wps-xiezuo, dingtalk, telegram, slack, discord, wecom, weixin, line, qq, qqbot

[projects.platforms.options]
# 平台特定配置
```

---

## 常见问题（FAQ）

下面这些是 issue 区里反复出现、维护者已经回答过的问题。每条都附上了
原始 issue / PR 链接，方便继续深入。

### cc-connect 是否支持 OpenClaw？(issue #501)

支持。OpenClaw 通过 [Agent Client Protocol (ACP)](https://agentclientprotocol.com/get-started/agents) 接入。
cc-connect 内置了 `acp` agent 类型，可以和任何 ACP 兼容的 CLI 通信，
包括 OpenClaw 的 `openclaw acp` 子命令。

最小配置示例（完整版见 `config.example.toml` 中 `# --- Example:
OpenClaw (Gateway-backed ACP bridge) ---` 段）：

```toml
[[projects]]
name = "openclaw-acp"

[projects.agent]
type = "acp"

[projects.agent.options]
work_dir = "/path/to/project"
command = "openclaw"
args = ["acp"]
display_name = "OpenClaw ACP"
```

**远端 Gateway 必须先完成配对授权。** 如果你把 cc-connect 指向
远程 OpenClaw Gateway（`args = ["acp", "--url", "wss://..."]`），
必须先配对，否则所有回复都会是空消息：

1. 启动 Gateway：`openclaw acp --url wss://your-gateway:18789`
2. 另开终端执行：`openclaw pair`
3. 在 OpenClaw UI 里同意配对请求
4. 完成后 cc-connect 才能与已授权的 Gateway 通信

OpenClaw 回复空消息几乎都是漏掉了配对步骤（issue #432）。在排查其他
原因之前，先重跑 `openclaw pair` 并在 UI 中重新授权一次。
参考：<https://zhuanlan.zhihu.com/p/2005687480976970296>

### 个人微信群聊 — 如何获取正确的 `chat_id`(issue #805)

个人微信（`weixin` 平台）支持群聊。要把机器人绑定到某个群，需要把
`[[projects.platforms.options]]` 里的 `chat_id` 设置为**群聊 ID**，
而不是个人用户 ID。群聊 ID 一定以 `@chatroom` 结尾，例如：

```toml
[[projects.platforms]]
type = "weixin"

[projects.platforms.options]
token = "ilink_bot_bearer_token"
chat_id = "your_group_chat_id@chatroom"   # 群聊 ID 以 @chatroom 结尾
```

**获取群聊 ID 的方法：**

1. 启动 cc-connect，并让机器人加入目标群。
2. 让群里任意已知允许的用户在群里发一条消息。
3. 查看 cc-connect 日志，消息到达时会打印带 `@chatroom` 后缀的
   `chat_id`。把那个值原样填到 `chat_id` 即可。

把 `chat_id` 留空（或不写这个键）就表示响应机器人所在的所有聊天。
填具体值则只响应那个群/个人。

常见坑：

- **「怎么把机器人加进群？」** 个人微信机器人没有"邀请机器人入群"
  的 API；只能由已经扫码绑定 ilink 的微信号，在群里发起"添加"或把
  机器人的二维码发到群里、让群里的人扫码添加。和把普通好友拉进群
  一样。
- **群里发消息机器人不响应** — 检查是否把 `chat_id` 绑到了别的用户/
  群，或 `allow_from` 限制了别的用户，把当前用户也加入。
- **私聊能回、群聊不回（或反之）** — 复制一份 `[[projects.platforms]]`
  块，一份 `chat_id` 填群 ID、另一份留空，就能同时覆盖私聊和群聊。

更多关于 `weixin` 平台的内容见 [docs/weixin.md](./weixin.md)。

### Telegram 代理 / 出站限制 (issue #245)

Telegram 平台在 `[projects.platforms.options]` 里直接支持 HTTP 和
SOCKS5 正向代理。不需要配系统级代理或 sidecar，per Telegram 实例
设置即可。

```toml
[[projects.platforms]]
type = "telegram"

[projects.platforms.options]
token = "${TELEGRAM_BOT_TOKEN}"
proxy = "http://127.0.0.1:7890"     # 或 socks5://127.0.0.1:1080
proxy_username = ""                  # 代理无鉴权时留空
proxy_password = ""
```

`proxy` 同时接受 `http://` 和 `socks5://` 两种 URL，鉴权可选。
代理只作用于该 Telegram 实例的 Bot API 请求，不会影响其他平台或
管理后台的出站。

完整说明见 [docs/telegram.md](./telegram.md#21-optional-use-a-proxy)（英文原文，
`docs/telegram.md` 目前只有英文版）。该配置由 PR #389 引入。

## 主动刷新服务商模型列表

发送 `/model refresh`，或在 `/model` 卡片点击“刷新列表”，即可立即查询当前服务商。Codex 和 Claude Code 均支持。此命令会跳过配置文件及本地目录中的旧列表，成功后保存结果，后续打开 `/model` 及重启后都能使用。刷新不会切换当前模型，也不会打断正在执行的任务；手动登记过的模型仍可选择。

服务商需要提供兼容的 `/v1/models` 接口。地址可以是根地址，也可以已经包含 `/v1`。请求失败、返回空列表或超时时会保留旧列表并提示原因。不同服务商及地址/鉴权设置使用独立缓存，需要更新时再次刷新即可。主动刷新会展示服务商返回的模型，包括网关自定义名称；使用时请选择兼容当前 Agent 的模型。

### 用表单添加 Provider

在飞书输入 `/provider`，点击 **New**，分别填写 Provider 名称、API 地址
（Base URL）、API Key 和可选模型，然后点击 **保存**。此操作需要管理员权限。
校验失败时会提示具体字段并保留输入；保存成功后刷新列表，可直接选择新 Provider。
点击 **取消** 关闭表单，不保存配置。

菜单固定为四行：**导入 / 导出**、**New / 强制同步**、**添加服务商**、**返回**。
“添加服务商”继续提供预设服务商选择和关联已有服务商；不支持表单的平台可使用
`/provider add`。

# CC Connect v0.7 分支操作说明

跨实例协作从 `fork-v1.5.1-beta.18+relay-v07.1` 开始提供。
`fork-v1.5.1-beta.19+relay-setup.1` 补齐首次邀请引导、当前 Cloud Studio 域名识别和小屏按钮布局。
`fork-v1.5.1-beta.20+relay-display.1` 增加可恢复配对、实例范围授权、默认权限和主动审批卡。
代码及隔离测试与真实平台/公网验收、发布、部署是不同状态；不得把工作区二进制替换进现有 daemon。
发布和安装仍遵守仓库 AGENTS.md 的 Actions Release → 内置 updater 门槛。

## 本机可靠任务

目标机器人私聊输入 `/bind here`，任一有权限的管理员开启 `/relay on`；
来源私聊输入 `/bind 目标项目名`。同一实例保留原项目名及原绑定方式。

来源模型调用：

本机管理员也可通过受限管理 socket 的 `relay peer --request-file` 配置现有会话。
`operation: "inbox"` 为 `owner.project` 登记 `owner.session`；
`operation: "bind"` 把该来源会话绑定到 `project: "目标项目@实例别名"`。
两者要求真实存在的会话、匹配的平台、明确项目管理员及已启用的 bind/relay 权限；
跨实例绑定仍验证对端授权和收件代次。该入口由本机 OS 权限保护，不向公网开放，
也不替代聊天中 `/bind` 的私聊校验。不得猜造会话标识或直接修改任务数据库。

```sh
cc-connect relay send --to target "审阅修改，给出结论"
cc-connect relay pending
cc-connect relay query TASK_ID
cc-connect relay stop TASK_ID
cc-connect relay ack TASK_ID
```

直接复用进程注入的 `CC_PROJECT`、`CC_SESSION_KEY`、`CC_DATA_DIR`。
不要修改这些变量冒充其他机器人。CLI 与 daemon 之间仍使用本机管理 socket；它不会公开到互联端口。

等待超时会返回固定任务 ID，目标继续工作，完成后来源原聊天自动补送。
来源正在处理其他消息也能收到通知。通知不会打断或自动恢复模型轮次。
用户可以在来源原窗口说“读取 TASK_ID 的结果并接着处理”，由模型查询后继续。
`ack` 是调用者明确声明已读，**不是**模型已经完成后续工作的证明。

| 查询字段 | 含义 |
| --- | --- |
| `state` | 目标执行状态；`completed`、`interrupted`、`unknown` 等 |
| `dispatch_started` | 从此可能已调用 agent，不能据此自动重做 |
| `source_received` | 来源 daemon 已持久保存结果 |
| `source_chat`、`target_chat` | 平台发送接口是否确认；不证明人已经看过 |
| `attachment_chat`、`delivered_artifacts` | 独立的附件投递状态与已投递文件 ID |
| `tool_returned` | 同步工具返回已准备好；不等于模型已读 |
| `model_read` | 来源按任务 ID 显式 `ack`；不自动推断模型后续处理状态 |

文字和附件分别重试。平台已经收到但确认丢失时可能重复投递；当前语义是至少一次。
平台不支持附件或文件超过其自身限制时，文字通知仍送达，可按任务 ID 取回文件。
结果已产生但存储失败时停止接新任务，不能重新执行操作来补造结果。

## 两个实例：本地连接 Cloud Studio

一个实例是一套独立 daemon；同机不同 daemon 也必须配对。
下面假定 Cloud Studio 项目是 `worker`，本地项目是 `desktop`。

1. 在 Cloud Studio 的机器人管理员私聊中输入 `/relay`，点击 **实例连接**，
   点击 **生成配对邀请**。每次都先确认实例别名（例如 `studio`）。首次识别到 Cloud Studio 后，
   自动使用平台代理和建议端口 `9000`，不展示证书或私钥字段。已有入口直接复用，不更换节点身份。
   高级设置在 **提供连接入口**，按 Cloud Studio、已有 HTTPS 代理、已有证书三种模式分别显示字段。
   自动路径优先使用 daemon 的 `X_IDE_SPACE_KEY` 和 `IDE_APP_ACCESS_URL_DOMAIN` 生成
   `https://${X_IDE_SPACE_KEY}--${PORT}.${IDE_APP_ACCESS_URL_DOMAIN}`；
   旧环境仍支持 `https://${X_IDE_SPACE_KEY}--${PORT}.${X_IDE_SPACE_REGION}.${X_IDE_SPACE_HOST}`。
   已识别平台但元数据不完整时，只补充平台提供的完整 HTTPS 公网端口链接，无需证书文件。
2. 管理员在 Cloud Studio 平台公开对应端口。**这一步属于部署操作，需要单独授权**；
   CC Connect 不会自动修改端口公开、防火墙或安全组。
   候选地址、容器内监听、平台公开、外部 WSS 可达必须分别检查。
3. 在 `worker` 原私聊中 `/relay on`、`/bind here`。
4. 在实例连接菜单点 **生成配对邀请**，收到 `cc-connect-invitation.txt` 附件；
   若首次配置时已经收到且尚未过期，可以直接使用。菜单七个操作均为一行一个按钮。
   邀请 10 分钟有效、单次申请使用，编码上限 950 字符；不截断。
   将文件内容交给本地管理员，**不要作为聊天正文发给模型，也不要放入 URL**。
5. 在本地 `desktop` 管理员私聊打开 `/relay` → **实例连接** → **连接其他实例**，
   在保密输入框粘贴邀请。提交后先验证 Cloud Studio 节点公钥身份。
6. 下一张申请表已填入核验后的对端名字、来源项目、可授权目标和默认权限。
   默认勾选 `submit,query,stop,input,artifact`，`read` 不默认授予。可以通过多选项修改，
   不改即可下一步。双方具备实例管理员授权时，可选择整个实例，默认包含现有项目并授予双向任务权限；
   今后新增项目默认不继承，可显式开启。确认最终项目/操作后生成对应核对短码。
7. 邀请端原管理员私聊自动收到审批卡，两端核对短码后直接点击 **批准** 或 **拒绝**。
   不需要抄写申请 ID 或英文决定。中文、繁中、英文、日语、西语均有对应按钮。
   兼容命令 `/relay peer approve REQUEST_ID laptop`；审批人仍须具备所选范围的管理权限。
8. 申请端自动获取批准结果并建立连接，卡片区分已批准和已连接；旧 **确认/刷新** 按钮显示当前状态。
   两端实例菜单显示对端连接状态后，在来源原窗口 `/relay on`、`/bind worker@studio`。
9. 来源模型执行 `cc-connect relay send --to worker@studio "任务说明"`。
   任务进入 worker 正常会话，保留工作目录、上下文和权限请求；忙碌直接拒单，不排队。

URL 和别名不是身份；稳定身份是受保护的 Ed25519 节点密钥。
Cloud Studio 代理终止 TLS 时采用明确的受信代理模式，应用层仍认证节点。
该模式信任平台代理处理内容；不是对平台端到端保密。
代理后端应只允许受信代理/受控网络访问，不把本机管理 API 暴露出去。

`/bind` 列出当前聊天绑定；`/bind -worker@studio` 删除一个绑定，`/bind remove` 删除当前聊天全部绑定。
目标 `/bind here` 换到不同窗口会轮换收件代次，远端必须重新 `/bind`；旧任务仍回原路由。
网络任务在目标 live 关闭时拒绝，不回落到原群聊自动审批路径。

## 反向任务、多个实例和权限

一条认证 WSS 已支持双向通信，默认由使用邀请的一端持续拨号。
`desktop → worker` 的结果沿原任务返回，不需要反向绑定。
若 worker 要主动给 desktop 派新任务，则在本地实例 **权限设置**中对 `studio`
授予 `worker → desktop`，本地 `/bind here`，Cloud Studio `/bind desktop@laptop`。
不需要本地另开放公网端口。

| 已配对拓扑 | 可直接通信 | 仍需增加的配对 |
| --- | --- | --- |
| A ↔ B | A、B 双向；新任务还需各方向权限/绑定 | 无 |
| A ↔ B，A ↔ C | A 与 B、A 与 C | B 要调用 C，必须 B ↔ C |
| N 个实例只连接 A | 各节点与 A | 任意两个其他节点之间的直接边 |

没有固定转发、打洞、全网发现或自动多轮编排。
连接地址改变时用 **修改访问地址**填对端别名和新 HTTPS URL；仍须验证原节点身份。
更换节点密钥表示新身份，必须重新配对；不要复制同一节点数据库同时运行两个 daemon。

**权限设置**操作字段接受逗号分隔的 `submit,query,stop,input,artifact,read`；
`query` 包含取结果，`artifact` 包含取已封口产物。要正常收取任务结果，请同时授权 `submit,query`。
权限菜单列出当前授权，可以增加、修改同一项目组合或移除单条规则，保留无关规则。
整实例授权下移除一个指定项目组合会新增明确拒绝例外，拒绝优先；重新添加该组合可解除例外。
删除整实例规则只撤销该规则，独立授予的项目规则仍然有效。全部撤权使用受保护本机接口 `revoke-all`。
撤权不清除任务去重水位，已经执行的任务不会因重新授权而自动重做。

整实例权限需要运维明确配置实例管理员。飞书的不同 App 用户 ID 互不等同，
授权绑定到精确的 `project + platform + user`，该身份还必须是对应项目的管理员。
可在配置中设置 `[[relay.instance_admins]]` 的 `project`、`platform`、`user`，
或通过受保护的本机管理接口执行 `instance-admin-add` / `instance-admin-remove`。
普通聊天中的项目管理员不能自行提升为实例管理员。撤销管理员身份会阻止后续实例授权，
已有 peer 授权须另行撤销；这两个操作不可混为一谈。

特殊项目名（空格、中文、`@` 等）先在 **项目对外别名**中指定 ASCII 别名，
例如 `本机项目 → desktop`。网络来源/目标字段都使用别名，本机 CLI 的 `--from`
仍使用实际项目名。别名不能覆盖其他本机项目名，也不能重新指向另一项目。
精确匹配已有本机项目名优先，因此已有含 `@` 的本机名称仍走本机路径；
远端地址若与本机完整名称重合，请为对端选择另一个实例别名。
项目对外别名创建后不允许静默重映射或重命名；迁移时先明确撤销旧授权/绑定，再建立新映射。
实例自身显示名可修改且不更换节点密钥，对端已有的本地备注和 `项目@实例` 绑定名不会自动变化。

## 等待、失败与恢复

未领取邀请有效期为 10 分钟；领取后使用独立的 30 分钟审批期限，原邀请倒计时不再影响批准。
表单草稿保存 30 分钟，实例菜单提供恢复入口。临时失败保留已修改权限和同一申请，
保密输入框不回显邀请；尚未完成核验的邀请需要重新粘贴。
最终状态保留 7 天供旧卡查询，清理记录不等同于撤销已经建立的 peer 权限。

同一目标每次只有一个状态查询，最多四个目标并发。认证长轮询最多 20 秒，
临时失败采用退避并遵守 `Retry-After`；每份申请最多 180 次尝试、连续失败最多 8 次，
且受审批截止时间限制。确定失败、拒绝、取消、真正过期均停止正常查询；
本地取消最多再做四次终态同步。断网时不能保证双方立即一致，对端仍受自己的期限约束。
取消晚于批准时保留已批准 peer，卡片提示通过撤权停止授权，不删除已经建立的连接记录。

审批卡和结果通知分别记录投递状态，每个阶段最多尝试五次；网络发送失败不撤销已保存的申请。
通知未送达时，从实例菜单打开申请继续。平台发送成功不代表用户已读，也不代表任务已执行。

## 输入、交付产物和只读目录

```sh
# 来源：先预传输入，再接单；多个 --input 可以重复使用
cc-connect relay send --to worker@studio --input /absolute/input.txt "处理这个文件"

# 目标模型在当前任务内：从提示词读取本轮 TASK_ID，显式导出固定字节
cc-connect relay artifact export --task TASK_ID --file /absolute/report.pdf

# 来源：按任务 ID 下载到来源 daemon 的受保护缓存，输出 file_id → 本机路径
cc-connect relay artifact get --task TASK_ID
```

`--input` 用于跨实例目标；本机项目目标传入该参数会明确拒绝，不会忽略文件后执行。
输入上传、哈希和跨盘复制不占执行锁。校验后输入准备到目标当前工作目录的
`.cc-connect-relay-inputs/FILE_ID`；提示词提供路径及原名，文件权限只读。
目标 agent 的正常沙箱仍需允许读取这个工作目录。上传期间真人会话照常可用。
只有齐全、已校验的输入才能接单；如果窗口或工作目录后来变更，应重新上传并绑定。

导出必须显式带任务 ID，校验当前项目、会话和执行轮次，成功前已经快照、哈希和登记。
导出后修改原文件不改变交付字节。任务终态封口后不能追加导出。
长驻 agent 不依赖每轮更新环境变量。原 `cc-connect send` 始终发本机当前窗口，
不是跨实例产物接口。

每文件 64 MiB，文件缓存 256 MiB，最多 4 个并发上传、每任务 32 个输入和 32 个产物，
块大小 48 KiB；文件数量另有限额。工作目录输入副本额外占用磁盘。
未提交暂存和未完成上传 30 分钟后清理，已固定任务文件保留 7 天；每分钟执行清理。
断线后结果可恢复，未完成上传需重新传，不自动换任务 ID 重做操作。
后台大结果和附件传输使用独立的最长 5 分钟时限，不受单次控制查询的 3 秒时限限制；
期间心跳、停止、其他文字通知继续处理。超出传输时限会按原任务记录重试，不能因此重新派发任务。

目标管理员在 **只读共享**填写对端、来源项目、目标项目、共享名和绝对目录，
并在权限表授权对应 `read`。来源：

```sh
cc-connect relay share list --to worker@studio --share docs --path .
cc-connect relay share stat --to worker@studio --share docs --path README.md
cc-connect relay share read --to worker@studio --share docs --path README.md --output /absolute/new-copy.md
```

只读 API 没有写入/删除操作；路径相对授权根，最多列出 256 项。
读取先快照再分块，完成后校验摘要；拒绝越界、特殊文件、硬链接和挂载跨越。
Linux 使用根句柄和 statx 挂载标识；Windows 使用根句柄相对 NtCreateFile、
OBJ_DONT_REPARSE 和句柄卷/链接信息。Windows 仍须真实机器验收；其他系统文件共享关闭。
这层文件协议不限制目标模型账号自身原有的系统权限。

## 没有原生表单的平台：本机安全 CLI

本机管理 socket 属于同一 OS 账号信任边界。将 JSON 请求放在权限 0600 的文件中，
用下列命令发送；不要把邀请或私钥放进命令参数、聊天、日志或仓库：

```sh
cc-connect relay peer --request-file /private/status.json
cc-connect relay peer --request-file /private/invite.json --output /private/new-invitation.txt
cc-connect relay peer --request-file /private/claim.json --invitation-file /private/new-invitation.txt
```

所有请求带真实管理员 `owner`：

```json
{
  "operation": "status",
  "owner": {"project":"desktop","platform":"feishu","user":"REAL_ADMIN_ID","session":"REAL_SESSION_KEY"}
}
```

将 `operation` 改为以下值，并添加对应字段：

| 操作 | 字段 |
| --- | --- |
| `listen` | `alias`、`listener`（示例见证书文档） |
| `invite` | 需要 CLI `--output`，凭据仅写文件，不打印 |
| `probe` | 用 `--invitation-file` 导入；先核验身份，不消耗邀请 |
| `claim` | `alias` 和 `scopes:[{"source":"desktop","target":"worker","operations":["submit","query","stop","input","artifact"]}]` |
| `approve` / `reject` | `id` 申请 ID、`alias` 对端别名；仅原邀请管理员会话 |
| `grant` | `node` 对端完整身份、`scopes` 要增加/修改的规则；保留无关规则 |
| `revoke` / `revoke-all` | 前者移除 `scopes` 中的规则，后者撤销该 `node` 的全部传入授权 |
| `instance-admin-add` / `instance-admin-remove` | 由受保护本机管理入口授予/撤销精确 `owner` 的实例管理身份 |
| `share` | `share:{"Node":"NODE_ID","Source":"desktop","Project":"worker","Name":"docs","Path":"/absolute/docs"}` |
| `address` | `node`、`url`；核对原节点签名后保存 |
| `alias` | `alias` 对外项目名、`project` 实际项目名 |
| `discover` | `url` 已配置候选；或 `cloud:"tencent-cvm"` 显式查询 CVM 元数据 |

`claim` 返回两端核对短码，先核对再批准。实例状态包含待批准申请、连接配置和证书状态。
示例中的平台和管理员只是结构说明，不是默认身份。

## 外部客户端探测与未完成验收

在另一网络、已获准运行该版本的客户端中：

```sh
cc-connect relay probe --invitation-file /private/invitation.txt
```

此命令使用临时独立身份，正常校验 TLS、执行 WSS Upgrade、核验邀请固定的节点公钥；
不使用浏览器 Cookie、不消耗邀请、不访问现有 daemon。
成功只证明**这一时刻、这个客户端**到入口的 WSS/身份核验成功。
长时连接、平台限速、睡眠、实际附件/表单仍须按 [验收步骤](relay-acceptance.md) 操作。

普通云自动入口、证书申请和续期见 [证书生命周期](relay-certificates.md)。

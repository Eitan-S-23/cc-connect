# Relay v0.7 开发验证记录

工作区：`/workspace/codex10/cc-connect`；开发归档分支：`feat/relay-v07`；发布分支：`release/relay-v07`。
基线：用户 fork `Eitan-S-23/cc-connect` 的 `d4ca301b70f7eb40228ead9fa81c4c2d30c64750`。
交付提交号见开发包 `DELIVERY.json`，或在本工作区执行 `git log -1`。
开发开始和交付前均核对了远端 main，仍为上述提交；保留原评审副本。

## 完成范围和运行状态

| 阶段 | 实际实现与本地证据 | 尚待外部验收 |
| --- | --- | --- |
| A | SQLite 持久任务、迟到结果、来源自动通知、查询/停止/ack、固定轮次、重启恢复、投递失败与重试 | 实际长驻 agent 的取消/恢复及平台通知 |
| B | 直接认证 WSS、配对与逐项目权限、绑定/恢复/隔离、输入/产物/只读目录、Cloud Studio 候选 URL、表单和 CLI；两个 OS 进程双向任务与文件、三个节点无隐式转发 | Cloud Studio 外部无 Cookie WSS、代理限制、真实表单/附件、Windows 运行时 |
| C | 候选地址、ACME IP shortlived HTTP-01、账户复用、续期、热加载、失败退避/通知、到期拒绝、现有代理/证书入口 | 公网 TCP 80、真实 CA 签发/续期与云网络 |

本次只有开发与隔离测试。没有推送、发布 Release、安装程序、修改真实绑定/防火墙/公开端口，
也没有更新或重启现有服务、申请生产证书。自动 HTTPS 聊天按钮按方案保持隐藏，
显式 CLI 配置已实现，供后续授权验收使用。D 转发不在本次范围内。

## 已执行的检查

Linux 本地工具链为 Go 1.25.14（模块要求 1.25），并发限制 `GOMAXPROCS=2`、`-p 2`。
使用工作区私有 GOPATH/GOCACHE。下表命令省略这些环境前缀；日志在
`/workspace/codex10/.local-state/`，交付包附所列主要日志。

| 检查 | 结果 | 日志 |
| --- | --- | --- |
| `go build ./...` | 通过 | `relay-build-final-snapshot.log` |
| `go test ./...` | 通过 | `relay-tests-final-snapshot.log` |
| `go test -race -p 2 ./... -count=1 -coverprofile=... -covermode=atomic -timeout 8m` | 通过；无数据竞争报告 | `relay-final-race-coverage.log` |
| 同次全仓 atomic coverage | 通过；全仓语句覆盖率 55.0%，core 67.4% | `relay-final-coverage.out`、`relay-coverage-summary.log` |
| `go test ./core -run '^TestCUJ_' -count=1` | 通过 | `relay-cuj-final.log` |
| `go test -tags=smoke,no_web ./tests/e2e/...` | 通过 | `relay-smoke.log` |
| `go test -tags=regression,no_web ./tests/e2e/...` | 通过 | `relay-regression-final.log` |
| 14 项现有 benchmark，`-benchtime=20x` | 通过；有限次数运行，不代表生产容量结论 | `relay-performance.log` |
| golangci-lint v2.11.4，指定累计基线 `0c520f44dd85401e9907ca363d0e190d6d56cfa1` | 通过，0 issues | `relay-lint-final-snapshot.log` |
| actionlint v1.7.8 | 通过，包括新增 Linux/Windows relay 工作流 | `relay-actionlint.log` |
| Windows amd64：内部模块 build、relayfiles 测试交叉编译、CLI `goolm,no_web` build | 通过；不是 Windows 运行验证 | `relay-windows-delivery.log` |
| `go mod verify` | 通过 | `relay-module-verify.log` |
| frozen pnpm lock 安装、web build | 通过；保留原有 bundle 大小提示 | `web-build.log` |
| gofmt、`git diff --check`、core 依赖方向与凭据字面量检查 | 通过 | 源码差异检查 |

最终 race/coverage 同时运行，包含本机 `@` 项目兼容及终态缓存的完整代码快照。
新增模块的语句覆盖率：relaytask 74.8%、relaypeer 65.3%、relayfiles 48.0%、relaycert 63.5%；
平台专属文件分支和外部环境仍须独立验收，覆盖率不代表这些环境已经运行。
开发归档中的专用 CI 工作流已通过本地语法检查。后续获得推送/发布授权时，
GitHub 登录缺少新增工作流的 `workflow` scope，因此发布分支复用仓库现有完整 CI、
Windows 全仓验证及 Release 工作流，不新增工作流文件；功能源码和测试与开发归档一致。
本报告记录开发时的本地验证；远端检查与发布结论以对应 PR、Actions 和 Release 为准。

首次 Windows CI（run `47375833712`）发现五个测试可移植性问题：三个持久任务库
未在测试清理中关闭、重启测试使用 `/` 拼接路径、证书测试将 Unix mode 当作
Windows ACL。发布分支补齐关闭、使用 `filepath.Dir`，并只在 Unix 检查 mode；
Windows 仍完整执行证书保存、续期、重载和过期拒绝断言。Windows 数据目录 DACL
保持部署时的明确前置条件，不以测试通过声称已完成实际 ACL 验收。
功能源码未因这些测试修正而改变；最终 Windows 结论以修正提交的 Actions 为准。

## 行为证据与回归

- `relay-regression-before.log`：在原基线复现等待超时后来源丢失通知、目标平台最终发送失败覆盖执行结果。
- `relay-b-attachment-before.log`：开发中复现附件失败阻止文字完成通知。
- `relay-review-before.log`：开发中复现特殊本机项目导出失败、显式来源别名被忽略、邀请附件进入模型路径、
  本机输入被忽略、握手升级后不遵守 context 取消/截止时间。
- `relay-active-submit-before.log`：开发中复现恢复查询抢在活动提交前封禁任务。修复后恢复与来源提交共享按目标的锁。
- `relay-slow-transfer-before.log`：开发中复现大结果持续撞上控制请求时限。修复后 bulk 传输有独立时限，关闭 manager 立即取消。
- `relay-terminal-cache-before.log`：同时开启 race/coverage 时，附件传输逐块解码大结果造成争用并超出用例时限。
  终态读取现使用有界缓存；每次事务失效、每次命中过期检查，返回值的可变字段独立复制。

这些 `before` 日志是预期失败证据，不是交付版本遗留的失败。对应回归均纳入当前测试。
慢速集成用例在 loopback TLS 写入处注入延迟，校验 2 MiB 结果、6 MiB 固定文件、
传输期间另一任务的停止响应（使用独立的控制请求时限，并在文件完成前返回），
以及通知不虚构模型已读。这不是生产环境时延 SLA。

`TestRelayTwoDaemonProcessesBidirectionalTasksAndFiles` 使用两个 OS 进程中的 Engine、
RelayManager、任务库、WSS 和文件存储；外部模型进程与聊天平台是替身。
它不是已部署的两台机器、真实机器人或所有 agent 适配器验收。

证书测试使用本地模拟 CA 的实际 ACME 协议、IP/profile 订单、HTTP-01 和 CSR，
并进行真实 TLS 握手验证轮换与过期拒绝。没有向 production/staging 公网 CA 下单。
Windows 已补设备路径、ADS、junction 和并发替换用例并交叉编译；真实运行结果仍待 Windows CI/独立机器。

## 用户可见语义

必须分别理解：目标执行完成、来源 daemon 持久收到、平台发送接口确认、调用者显式 ack，
以及模型后续工作是否完成。聊天通知不会自动唤醒已结束的模型轮次。
平台确认也不能证明人已读；确认丢失时文字或附件可能重复投递。

原窗口可以要求模型 `relay query TASK_ID`、读取文件，再 `relay ack TASK_ID` 并继续工作。
任务未知、断线、超时、停止不等于未执行或回滚；不会自动换新任务 ID 重做操作。

实际按钮和 CLI 用法见 [操作说明](relay-peers.md)、[可靠任务](relay-tasks.md)、
[证书生命周期](relay-certificates.md)。外部验收的具体资源、步骤和授权边界见
[验收计划](relay-acceptance.md)。

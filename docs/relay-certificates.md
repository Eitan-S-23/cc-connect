# 普通云入口与证书生命周期

本模块位于 `internal/relaycert`，通过 `relaypeer` 独立 WSS listener 使用。
本分支实现了自动入口配置和生命周期，但尚未完成真实公网 CA/云网络验收。
因此聊天菜单**不显示“自动准备 HTTPS”按钮**；已实现的本机管理 CLI 可用于经授权的独立验收。
现有 HTTPS 代理或证书仍可通过聊天表单使用，不依赖自动证书模块。

## 地址发现和状态

本机 `relay peer --request-file ...` 的 `discover` 操作先使用已配置 HTTPS URL，
或者显式选择 `cloud:"tencent-cvm"` 查询腾讯 CVM 官方元数据 `public-ipv4`。
失败时返回具体错误，允许人工覆盖。不会使用公网“我的 IP”回显服务判断入站地址。
IPv6 URL 必须带方括号。发现结果带 `reachability:"unverified"`。

配置的外部 URL、内部监听地址、HTTP-01 验证地址分开保存：

- 外部 HTTPS 端口是其他实例拨号的地址，可能为 443 或其他明确端口。
- HTTP-01 的公网验证端口始终是 **TCP 80**，与 WSS 端口不同。
- 本机监听成功不代表云安全组/防火墙开放，也不代表 NAT 支持入站。
- `relay probe` 从外部网络验证 WSS；ACME 验证成功只证明当时的验证路径。

没有自动修改云 API、安全组、系统防火墙或平台端口公开的代码。

## 自动 ACME 入口

下面是**配置文件示例**，不能在没有发布与维护授权时向当前 daemon 提交：

```json
{
  "operation":"listen",
  "owner":{"project":"worker","platform":"feishu","user":"REAL_ADMIN_ID","session":"REAL_SESSION_KEY"},
  "alias":"cloud",
  "listener":{
    "listen":"0.0.0.0:9443",
    "url":"https://203.0.113.10:9443",
    "trusted_proxy":false,
    "automatic":{
      "identifier":"203.0.113.10",
      "directory":"https://acme-staging-v02.api.letsencrypt.org/directory",
      "email":"administrator@example.com",
      "agree_terms":true,
      "challenge_listen":"0.0.0.0:80"
    }
  }
}
```

`203.0.113.10` 是文档地址，必须替换成真实归属于实例的公网地址；域名填实际域名。
仅管理员明确配置 `automatic` 且同意 CA 条款后才申请；默认没有 ACME 网络请求。
首次验证使用 staging；staging 签发的证书不被普通客户端信任，不能关闭 TLS 校验来连接。
真实验收需明确测试信任根或批准后使用 production CA。
生产 directory 为 `https://acme-v02.api.letsencrypt.org/directory`，不要无授权切换。

配置通过：

```sh
cc-connect relay peer --request-file /private/listener.json
cc-connect relay peer --request-file /private/status.json
```

启动监听后，证书尚未准备好时 TLS 握手拒绝；状态不会假称已经可用。
已经启动的 listener 不热改地址或 ACME 模式，避免意外丢连接；修改配置/迁移端口需要授权维护。
证书内容更新本身支持热加载，无需重启 daemon。

HTTP-01 监听默认 `:80`。80 已占用时返回端口冲突，不停止占用它的服务。
如已有反向代理，可以设置 `challenge_listen:"127.0.0.1:9080"`、`challenge_proxy:true`，
由管理员把公网 TCP 80 的 `/.well-known/acme-challenge/` 路由到该监听器，并保留原 Host。
这不会把验证端口改成 9080：CA 仍访问外部 80。其余路径返回 404，没有管理 API。

## 客户端、持久性与续期

使用固定版本 `github.com/mholt/acmez/v3 v3.1.2`，没有自行拼装 ACME 签名协议。
该版本支持 IP 标识、CSR IP SAN 以及 profile 字段。
IP 订单强制 `shortlived`，签发前检查 CA directory 确实声明该 profile；缺失就拒绝，
不降级到另一个 profile。仅安装 HTTP-01 solver，IP 不尝试 DNS-01。
域名订单使用 DNS identifier 的标准 HTTP-01，不申请通配符。

本地模拟 CA 测试实际接收 ACME 订单、校验 IP/profile、请求 challenge 资源并签署 CSR；
覆盖第二次申请复用账户。生产 CA 的策略、网络连通及实际 160 小时证书仍待实测。

账户文件按 CA directory 分离。账户私钥先落盘，再创建账户；创建响应丢失后用同一私钥恢复。
证书和私钥放在同一个 `current.json` bundle，文件写入/同步后原子替换，再更换内存指针。
不会加载“新证书配旧私钥”的组合。目录位于 daemon 数据目录的 `relay-certificates/`；
Unix 私钥文件权限 0600，目录 0700。Windows 文件继承数据目录的 DACL，
Go 的 Unix 权限位不能证明 Windows 访问控制；安装时须用 ACL 将整个数据目录
限制到服务账号和获准管理员。自动化证书生命周期测试不代替这一部署验收。

续期时间按实际 `NotBefore + 2/3 × 有效期` 计算，不把 160 小时写死。
后台每分钟检查，失败以 1、2、4…64 分钟退避，状态及下次尝试时间保存到磁盘。
重启后继续检查已保存证书；旧证书尚有效时继续服务，成功后热加载。
到期或尚未生效时新 TLS 握手拒绝，不跳过校验、不改用公网 WS 明文。
已建立且完成认证的 WSS 不因证书更新强制断开。

证书状态为 `awaiting_certificate`、`ready`、`renewal_failed`、`expired`。
管理员原窗口收到变化/失败通知；平台发送失败会记录日志，最新状态仍能通过本机 `status` 查询。
`last_error` 给出需要检查的 TCP 80 路由、CA、地址归属和磁盘问题。
本实现不自动完成云安全组配置，不承诺在任意代理/运营商网络下可达。

## 已有证书与受信代理

已有证书（目标 hostname/SAN 必须匹配，且在有效期内）：

```json
{
  "listen":"0.0.0.0:9443",
  "url":"https://relay.example.com:9443",
  "trusted_proxy":false,
  "cert_file":"/private/relay/fullchain.pem",
  "key_file":"/private/relay/privkey.pem"
}
```

填入 `listener`；每分钟重读并校验证书/私钥；错误更新保留仍有效的旧证书。
先原子替换文件，避免半写文件；两文件更新短暂不匹配时拒绝该次更新，下轮重试。

已有 HTTPS/WSS 代理：

```json
{
  "listen":"127.0.0.1:9000",
  "url":"https://relay.example.com",
  "trusted_proxy":true
}
```

由代理终止 TLS、转发 `/cc-connect/relay/v1` WebSocket Upgrade。
后端只能提供独立 peer handler，不能转发 Unix socket 或全套管理接口。
`trusted_proxy` 与 `automatic` 互斥。Cloud Studio 需要监听平台能访问的容器地址，
可用聊天表单的 `cloudstudio` 模式；具体公开、鉴权和最长连接限制以实测为准。

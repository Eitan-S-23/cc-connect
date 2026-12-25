# Native Provider Management

## 1. Scope

Project-local editing and batch removal through `/provider manage`. Shared global
definitions and other projects must remain unchanged.

The explicit all-instance sync option extends this contract: match both the
original effective URL and key across current/paired instances, independent of
Provider name. It retains names, models and unrelated options. Ordinary edits
remain project-local. Remote sync requires its own instance grant, distinct from
pairing, directory access and task execution. Local initiation requires verified
instance authority and a private chat.

## 2. Signatures

- `InspectProjectProviders(project) (*ProviderManageSnapshot, error)`
- `EditProjectProvider(project, ProviderEditRequest{ExpectedRevision, Name, BaseURL, APIKey})`
- `DeleteProjectProviders(project, names, expectedRevision...)`
- `Engine.SetProviderManageFuncs(inspect, edit, deleteBatch)`; delete takes names
  and the server-side expected revision.
- Exact native form actions: `edit-select`, `edit-submit`, `delete-preview`,
  `delete-confirm`, `sync-confirm`, `cancel` under `/provider manage`.
- `PrepareProviderSync`, `InspectProviderSync`, `ApplyProviderSync`: credential
  matching and per-project atomic CAS, wired by `SetProviderSyncFuncs`.
- Peer `provider_sync_prepare/apply/status`: authenticated connection generation
  and explicit `provider-sync` instance permission, rechecked at commit.

## 3. Contracts

`ThreadProviderSwitcher` 是全部支持 provider 的适配器共同实现的能力契约。
切换前通过 `ValidateThreadProvider` 校验目标 provider；命令或卡片切换后，
把所选 provider 名称持久化到既有会话，保留线程 ID 与历史。重启后菜单展示
和下一轮通过 `StartProviderSession` 按会话固定的 provider 快照启动或续接，
不修改项目默认 active provider；快照包含 provider 的 env、模型与所需代理。
无法在切换前完整校验跨 provider 续接的适配器实现 `ThreadResumeFallback`
并返回 true：续接失败时清空旧线程 ID，在同一固定 provider 上回退到新会话。
未实现该接口的适配器（Codex）保持严格 fail-closed，不自动丢弃原会话。
显式清空 provider 仍保留原有的重置行为。

删除 provider 后按名称重新绑定 active provider（被删的是 active 时回退到
剩余列表第一项，否则保持原 active 不变），并解除指向被删 provider 的会话
固定；会话 ID 与本地历史保留。Claude Code 的 thinking 重写代理按 provider
目标地址与 thinking 配置缓存，切换 active provider 不得关闭其他会话仍在
使用的代理；删除 provider 时只清理不再被引用的代理。

Codex uses process-local configuration for simple Responses endpoints. New
threads use `cc_connect_responses`. Resumed threads use the verified provider
ID in the saved rollout. Do not rewrite the rollout, put API keys in command
arguments or change shared auth files to switch these endpoints. The Actions
fixture must check the same CLI thread and previous input across two loopback
providers. Live provider model compatibility needs independent verification.

Use single/multi-select fields, not one button per provider. Forms bind to actor,
session, project, ID, step and expiry. Keys are accepted only on edit-submit,
never re-rendered, persisted as drafts or sent with cancel. Blank means retain.
Delete previews names, shared references and active-provider impact first.

Sync previews use a random one-use keyed credential proof; never send the old
key to peers. The new key remains only in the expiring owner form until confirm
and travels over authenticated WSS only to previewed authorized destinations.
Persist only secret-free receipts. Write an unknown-outcome receipt before config
effects, making retries query-only after an interruption. Never claim rollback
after an uncertain save or RPC. Permission revoke/regrant invalidates previews.
Match effective env credentials; ambiguous/cloud auth is not a URL/key match.
The complete matched provider list and config revision are checked inside the
same lock as the per-project save. Global definitions stay unchanged; matched
project references become local overrides. Partial outcomes are shown per target.

The config lock covers read, revision validation, mutation and atomic save.
Revision includes credentials, provider order, active selection, refs and related
global definitions. Keep it server-side. A stale card must not overwrite a newer
key or delete a same-name replacement. Runtime publication follows durable save.
Only affected sessions/workspaces lose live processes or retry state; conversation
history and unrelated session identities remain. For `ThreadProviderSwitcher`
adapters, affected sessions keep their backend thread ID whenever
`ValidateThreadProvider` accepts the updated provider snapshot (including
URL/Key edits, provider deletion rebound to the fallback provider, and forced
provider replacement); only adapters or snapshots that fail validation clear the
thread ID, and local history is always preserved. Shared edits create a local
override; shared deletes remove the local reference only.

Reconcile adapter environment precedence when editing URL/Key. Agy/Gemini use
GOOGLE_GEMINI_BASE_URL and GEMINI_API_KEY; Claude uses ANTHROPIC_*; Codex also
supports env_key and auth headers. Reject unsupported overrides before save.

## 4. Validation Matrix

| Trigger | Required result |
| --- | --- |
| Blank key | Preserve all original auth fields |
| Key-only concurrent change | CAS conflict; no save/runtime mutation |
| Duplicate submit | One durable effect |
| Wrong actor/expired ID | Visible rejection |
| Shared delete | Other projects/global definition unchanged |
| Save failure | Runtime and retry state unchanged |
| Unrelated workspace uses another API | Keep its process, ID and retry |
| Only URL or only key matches | Do not modify |
| Permission revoked/regranted after preview | Reject old preview |
| Repeated sync confirmation or uncertain response | Query same receipt, no second write |
| Offline/unsupported peer | Report separately; never mark all applied |

## 5. Cases

Base: select API, edit URL, save while retaining key. Good: remove several APIs
after one impact preview. Bad: edit Env while leaving an older effective key in
place or close every workspace merely because one API changed.

## 6. Required Tests

Run config CAS/shared-scope tests and core actor/expiry/runtime-isolation tests in
CI. `TestProviderNativeFormEngine_EditAndBatchDeletePersistWithoutLeakingKeys`
drives rendered Feishu cards through the real callback, Engine, temporary TOML and
runtime adapter. It must not call mutation helpers in place of callback delivery.

## 7. Wrong vs Correct

Wrong: validate the old preview outside the config lock, then overwrite a newly
replaced key. Correct: compare the exact revision inside the save transaction and
ask the user to reopen changed data. A callback regression is not native visual
acceptance; record published runtime and client rendering separately.

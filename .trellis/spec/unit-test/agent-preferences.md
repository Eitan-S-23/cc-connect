# Agent-Preference Regression Tests

## Storage And Engine

Use a real project-state file and session manager under `t.TempDir()`, with
stub agent/platform boundaries. Reconstruct a new store and engine rather than
asserting only the original in-memory selector.

- `TestAgentPreferences_CommandsSurviveRestart` and
  `TestAgentPreferences_CardsSurviveRestart`: select both settings, reconstruct
  the engine, and assert restored values. These failed before the fix.
- `TestAgentPreferences_SaveFailurePreservesSession`: use a directory as the
  destination file to force cross-platform write failure. Text and card paths
  retain selector values, session ID/history, retry and the store snapshot;
  both expose the localized save failure. These failed before the fix.
- `TestAgentPreferences_LastSelectionAndProjectIsolation`: last choice wins,
  choosing defaults is persisted, and projects, agent types and unrelated
  notification state do not interfere.
- `TestAgentPreferences_WorkspaceCommandsAndCardsSurviveRestart`: independent
  workspace settings through commands, cards and channel directory overrides;
  verify idle recreation and process restart as separate reconstruction paths.
- `TestAgentPreferences_WorkspaceCardFailureDoesNotChangeProject`: failed
  workspace construction produces an error instead of changing project defaults.
- `TestAgentPreferences_DefaultsAndInvalidState`: absent, legacy, corrupt and
  unsupported state retain defaults; queries/invalid reasoning never rewrite it.
- Cover canonical mixed-case aliases, concurrent selectors matching the disk
  snapshot, live mode updates retaining history, and failed updates retaining
  previously saved values through the next successful write.
- `TestCUJ_F1_ReasoningKeepsSessionAndRestartsProcess` 与
  `TestCUJ_F1_ReasoningQueuesRestartWhileTurnInFlight` 覆盖进程启动型推理强度
  适配器：空闲时保留会话 ID/历史并重启进程，回复进行中时保留会话与当前轮次
  并延迟重启。
- `TestCUJ_F1_ProviderResumeFallbackStartsFreshSession` 与
  `TestCUJ_F1_StrictPinnedProviderResumeFailureKeepsThread` 分别覆盖允许回退
  与严格 fail-closed 两类线程 provider 适配器；各适配器的
  `provider_session_test.go` / `provider_thread_test.go` 断言
  `StartProviderSession` 使用指定 provider 的 env、模型、续接 ID 且不改变
  active provider，并覆盖未知 provider 报错、Claude Code 按 provider 缓存代理
  与 Antigravity 固定会话的推理强度快照。
- `TestRemoveProviderRebindsActiveAndUnpinsSessions` 覆盖删除 provider 后按
  名称重新绑定 active provider 并解除会话固定。

## User Journey

`TestCUJ_C6_ModeSwitchAcknowledged/mode_and_reasoning_survive_restart` drives
`ReceiveMessage`: select mode, select reasoning, create a new session, query,
reconstruct the engine, and query both again. Assert user-visible replies.

Run focused preference tests, all CUJs, the full affected packages, `go vet` and
compilation with all cache/home/temp outputs inside the authorized project.
Report platform skips, unrelated baseline failures and live-test gaps separately.

## Codex Conversation Preservation

- Speed: `TestCUJ_SpeedCommandsAndCardsPreserveConversationAcrossRestart`,
  `TestSpeedSaveFailureAndInvalidInputPreserveState`,
  `TestSpeedPreferences_WorkspacesStayIndependentAcrossRestart` cover history,
  persistence, rollback and workspace scope. Codex speed tests assert actual
  exec arguments and App Server requests, including unchanged `turn/steer`.
  `TestCodexSpeedNativeCardPreservesConversation` exercises the rendered Feishu
  selector, verified operator and persistence failure on both backends.

- Use the real Codex adapter with Engine and a controlled subprocess to assert
  commands and card actions preserve the local session, backend ID and history;
  the next `exec resume` carries the same ID and selected effort.
- Exercise app-server construction and `thread/resume` through a controlled
  JSON-RPC process. Two turns must retain the thread and carry different selected
  efforts. Mid-turn steering keeps the first effort and cannot create a thread.
- Feed the rendered native Feishu select option into the actual callback for
  both backend configurations. Repeated clicks preserve disk and memory history;
  an excluded actor cannot change effort and failed persistence rolls it back.
- The mutation restores the old reset capability and must fail the Engine and
  native callback regressions before the fixed race suite passes.

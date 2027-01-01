# Live Delegation Tests

Use real Engine, SessionManager and RelayManager; stub only platform transport
and agent execution. Drive setup through ReceiveMessage, emit controlled agent
events, and assert actual target output before producing the final EventResult.

Remote handoff fixtures install and mark the final platform adapter ready before
starting peer pairing, which can notify registered engines asynchronously. Never
replace Engine.platforms after peer readers start. Guard that initialization
boundary, assert the registered/ready adapter identity, and restore the old pairing
order in the regression overlay to prove failure before and success after. Keep
the full handoff race gate; do not add sleeps or change production routing locks.
The handoff test transport captures only cards with the native handoff-accept
action. Early or late peer-pairing notices must not affect invitation counts or
recipient assertions. Keep send hooks and transport failures unchanged, and
restore the unfiltered capture in an overlay to prove the regression.

- CUJ: register B inbox, enable globally in A, bind B, dispatch, observe target
  progress/tool output, finish, verify A result and B conversation continuity.
- Activity: another chat, workspace, side session, legacy relay and teardown all
  reject dispatch. Simultaneous normal lock/reservation has exactly one winner.
- Concurrent relay: one accepted request, all other attempts rejected busy.
- Permissions: B receives the normal prompt, does not auto-approve, remains busy.
- Toggle: any bot controls the same setting; off persists over config on;
  an existing delegated task still streams and finishes.
- Timeout: accepted receipt, continued execution, busy reservation retained.
- Routing: wrong source chat, missing target, changed inbox and offline target
  cannot execute; all messages route to the target's actual inbox.
- Authorization: group/unknown private metadata, missing/non-admin actors,
  allowlists and revoked roles fail closed, including card callbacks.
- Persistence failure: runtime state and links remain unchanged.
- Result-cache expiry: use `testing/synctest` around the real SQLite fixture so
  durable writes cannot exhaust a millisecond expiry before the first read.
  Keep assertions for pre-expiry reads, cached expiry rejection, write
  invalidation, independent returned values and pruning.
- Original-session failure: wrong-workspace validation and backend resume errors
  finish delegated tasks explicitly, preserve the saved ID and never retry with
  an empty ID. Keep valid resume and first-use inbox journeys passing.
- Delayed inbox delivery: new user turns are rejected without queueing; both
  successful and failed delivery leave the next normal turn free of stale input.
- Legacy relay tests continue to pass with default off.
- Parent wake/PS: drive original chat input, child dispatch, parent idle, child
  completion, queued input and PS preview/confirmation through ReceiveMessage.
  The supplement reaches the original native session once and replies stay in
  the original chat. Exercise rendered Feishu callbacks, legacy missing message
  IDs, original-message journal reload and private remote Request serialization.
  Reject different actors/chats/runtimes, stop/new, blocked native states and
  changed generations; keep direct /ps and encrypted-cleanup CUJs passing.
  Completion and idle-review wakes both retain the original anchor. CI mutations
  must prove anchor capture/restoration/persistence and legacy turn protection.
- Source-consent lifecycle: existing verified YOLO covers create/write/read/delete
  without per-tool model reviews or fabricated human consent. Cover exact-chain
  inheritance through a default-mode middle agent and explicit parent Allow All.
  Questions still need a real original-main answer. Revoke on mode, conversation,
  workdir, binding, ceiling, boundary or stop changes. Reject retroactive grants,
  sensitive inputs and an intermediate worker minting its own YOLO authority.
  Keep source provenance private on remote requests and deep-copy journal reads.
  CI must disable grant consumption and prove this lifecycle regression fails.
- Review privacy: replay the real heredoc delegation prose containing
  AUTHORIZATION-INHERITANCE and plain tool authorization; prove it reaches
  source-mode consent. Keep native Authorization headers/assignments and nested
  JSON credentials blocked. A blanket-word mutation must fail this regression.
- `/new` archival journey: chat, new, list, fresh chat, restart, list, switch and
  history must preserve the original record without polluting either conversation.
  Cover native listings, empty/unavailable listings and agents without backend
  IDs. Exercise ReceiveMessage and rendered cards; prove old clearing code fails.
- Configured Claude stores: a project HOME or CLAUDE_CONFIG_DIR must remain
  resumable after Stop. Verify Provider/session override precedence, inherited
  and relative config paths, and reject other homes/workspaces. Listing, history
  and deletion must use the same store without touching a supervisor decoy.
- `TestLifecycle_UsesRegisteredPlatformIdentity` checks the actual Feishu/Lark
  constructor with cards enabled and disabled, including disconnect/reconnect
  and shutdown callbacks. Assert object identity, not only the platform name.
- `TestRelayLive_FeishuCardReadinessAndMutualBindings` uses three real Feishu
  card adapters with a local HTTP transport fixture and real engines. Register
  inboxes and all six directed links through commands; verify returned receipts
  and target inbox output in all directions, offline rejection without agent
  execution, and recovery for primary and late-joining shared-connection peers.
  Never set the engine's readiness map directly in this regression.

CI runs `go test -race -tags goolm -count=1 -timeout 10m ./...` and explicit CUJs,
then cross builds all six existing release targets. Local execution of tests
would compile Go and is excluded by the user's Actions-only build requirement.

Managed binding regressions must distinguish receiver consent, source effect
and receiver completion. Reopen the real journal to prove recovery, and restore
the pre-effect checkpoint to simulate a crash between the two durable stores.
Check that cancellation and expiry remove only the intent's exact grant even
when `TargetReady` was never checkpointed. Test the coordinator-as-receiver
case over a real TLS connection; checking only isolated state transitions misses
its different request origin. Include four failed cancellation attempts followed
by a managed resume, a late source commit, expiry after the source effect, and
third-party coordinator unpairing both before and after the source effect.
Assert actual grant/binding presence as well as visible cancellation uncertainty.
Backoff must not delay local recovery and old actions must not resurrect terminal
edges. Preview approval must fail before any independent consent is recorded.

For asynchronous Cron API tests, a result message does not mean `MarkRun` has
finished writing. Read `LastRun` under the CronStore lock and wait for durable
completion before fixture cleanup. Do not remove this check or add arbitrary
sleeps to mask temporary-directory races.

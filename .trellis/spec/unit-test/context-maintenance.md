# Context Maintenance Regression Tests

- Prove accepted snapshots are not repeated after failed turns, restart, queued
  sends, retries or automatic wakes. Unknown Send/read outcomes retain context.
- Drive original-thread repair and explicit continuation/queue resume through
  ReceiveMessage using real Engine/SessionManager and boundary-only stubs.
- Exhaustion must pause preexisting and new input before unlock, retain native ID
  and child results across restart, reject PS/queue bypass and isolate other chats.
- /compress with a saved ID and no runtime must issue native compaction without
  ordinary prompts. Startup, permission, ID mismatch, timeout and stop remain
  fail-closed; repair cannot drain the held queue automatically.
- Cleanup preview/confirmation must reject wrong actors, expired/stale selection,
  changed rollout/projection, unsafe paths, pending runtimes and disabled commands.
- Use real native JSONL and SQLite WAL fixtures. Verify exact backups, first
  snapshot, user/tool/unknown fields, IDs, all record lengths and boundaries,
  scoped projection metadata, idempotency and rollback after atomic rename.
- Exercise Feishu-rendered callbacks through the engine, not only JSON decoding.
  Verify source chat/message, clicker identity and one long button per row.
- Require Linux/Windows failing-before/passing-after overlay proofs, full/race/CUJ
  suites and a real Codex maintenance fixture with a local mock API. No actual
  user robot/session is a development fixture; do not deploy test binaries.
- Registered CLI fixtures must persist native accepted input even when the model
  fails. Codex app-server fixtures implement exact-thread `thread/read` with
  `includeTurns`; Claude writes to its explicitly isolated effective config store.
  Never bypass production receipt verification to make a simulated recovery pass.
- An unbound native ID permits only one durable first-dispatch claim. Unknown
  delivery cannot replay after restart without an exact identity and receipt;
  failed pre-send persistence must roll back only its newly created claim.

- Exercise exact live terminal 429 proof with native empty completions and no
  error rows; retain original/short/manual/media/tool/recovery/unknown inputs.
  Queue serialization must preserve proof without adding any metadata to prompts.
- Verify unrelated empty rollout versus real incoming/outgoing native references,
  incremental-tail reads, stale prefix rejection, retired refused chains and
  backup-budget refusal without deleting earlier evidence.
- Prove one completed native turn may include exact manual supplements, but
  foreign threads or distinct turns still refuse cleanup. A settled-prefix receipt
  must preserve later appended turns and reject modified prefix boundaries.
- Prove unrelated encrypted backups cannot exhaust the selected retry-thread
  quota. Check configured/exact/oversized limits, linked scopes and insufficient
  physical disk reserve without deleting or moving any older backup.
- Refused maintenance checkpoints survive session reload independently of queue
  execution counts. Drive inspection and explicit retry through ReceiveMessage;
  require no new model input/history, unchanged native ID, queue count and pause.
  Cover wrong actor/route/provider/workspace/native thread, busy/disabled/unsupported
  state, bounded receipts, save rollback and explicit metadata-only discard.
  Render and click real Feishu pending/discard cards through the engine.
- Inject receipt settlement I/O failure after successful cleanup; retain committed
  metadata, hold automatic queues and reject cleanup replay without changing counts.
  Reject invalid or overflowed filesystem block counts before reserving disk space.
- A dedicated Linux/Windows gate uses pinned real Codex to generate history through
  a local mock API, then resume the cleaned history and read shortened inputs with
  the original ID. Cleanup/resume/read must send no additional model work request.
- The native gate also steers an actual running successful turn, preserves the
  supplement through cleanup/projection/resume and captures a settled prefix after
  closing the producer. Both native cases are mandatory: retain the original five
  model-call assertion. Each case keeps a 60-second context; the combined test
  timeout is three minutes and cold compilation has a five-minute process budget.
- Disable unrelated plugin bootstrap/prefetch, recommended plugins, apps and
  startup updates in that fixture only. Re-read effective native feature flags
  after start and resume; preserve the five model calls, original ID and all
  history/offset/backup assertions. Do not ignore temporary-directory cleanup
  failures or replace the real CLI with a fixture to hide locked plugin clones.
- Real Codex retry maintenance runs in a dedicated Windows job, independent of
  the long process/restart/full-suite job. Both jobs remain required; a native CLI
  runner startup failure must never substitute for full-suite assertions or skips.

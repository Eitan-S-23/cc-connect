# Provider Quota And Retry Cleanup

Quota and native usage are independent. Only selected-provider credentials,
verified interfaces or explicit overrides can query quota. Credentials never
enter model prompts, cards, journals or logs. GET requests reject redirects,
public plain HTTP, malformed/oversized responses and unverified units. Cache
keys include endpoint, key, interface, unit and scale; coalesce requests,
bound entries and retain visibly stale successful values. Missing is unknown,
unlimited is not an invented balance, key quota is not account balance.

Per-bot footer display and auto-refresh default off; default interval 60s,
range 30-3600s. Poll only active work, not every card update. Manual refresh
has a 10s cooldown. Settings forms pin verified actor/chat, expiry and expected
state, persist before publication and stack long buttons. Disabled-command
and admin gates apply to typed and clicked operations.

Retry cleanup is an independent default-off per-bot setting. Track exact queue
item/automatic retry provenance through native prefix checkpoints and prompt
digests. Corroborate terminal success in native history, not Send success or
HTTP 200. Keep original requests, manual supplements, useful partial output,
tools, IDs, links and unknown records. Do not apply global /clean-context to
an automatic retry chain. A repeated successful execution is never noise.

Live terminal provider failures may corroborate a failed checkpoint even when
Codex only persisted an empty task completion. Bind immutable native thread/store,
prefix offset/hash, prompt digest and bounded chain/attempt IDs; persist with the
existing queue, not a new polling database. Never infer association by timestamp
or searching unscoped logs. Metadata stays out of prompts. Unknown, synthetic,
cancelled or useful-output attempts remain protected; native success still needs
real output or tools. Codex may accept more than one user input only inside one
unambiguous completed native turn with a matching original input. Preserve every
successful-turn input, including manual/media supplements. Pin a settled native
prefix after teardown; later turns cannot corroborate or be edited by this chain.

Save a scoped maintenance receipt before cleanup and retain its exact checkpoints
after refusal. Retire execution provenance, not failed maintenance evidence.
Receipts live in the existing session store and are bounded to four per local
conversation without silent eviction. Pin project/source/native thread/agent/
workspace/provider. `/queue cleanup pending` is administrator-only inspection;
`retry <id>` performs only explicit idle maintenance and never sends work or
resumes paused tasks. Duplicate/stale/wrong-scope/disabled commands cannot act.
`forget <id>` previews metadata-only discard and `forget-confirm <id>` removes
only that receipt, never native history or backups. A committed receipt with
failed settlement is not eligible to run cleanup again.
Retain its committed in-memory state after a failed receipt write, and hold both
automatic input and saved queues on actual receipt/protection I/O failures.

Reuse an incremental native prefix SHA-256 state within one runtime and rehash
only the newly appended tail. Final settled-prefix verification is a single
ordered pass. Replacement, truncation and ambiguous prefixes remain fail-closed.
New retry backups use repair-backups/retry-history/<SHA-256(native ID)> in the
adapter's verified native store. Check only that thread's retry directory,
including projection journals/receipts. Default 512 MiB; an administrator may
set 16-16384 MiB per bot with `/queue cleanup budget <MiB>`. Other threads and
legacy encrypted/context-repair backups do not consume this quota. Independently
require free disk space for three times the pending backup bytes plus 64 MiB
of reserve. Fail closed on invalid/unavailable space information and linked paths.
Do not migrate, evict or delete existing backups. Reconcile both legacy and
new thread-scoped Codex projection journals on original-thread resume.
NetBSD requires Statvfs.Bavail and Frsize, not its empty Statfs_t compatibility
placeholder. Cross-compile the native space-check files to guard that API boundary;
this does not claim full NetBSD support for unrelated native SQLite dependencies.

Before the next queued turn, close and await only the exact current runtime,
pin native ID, selection and effective native store; back up first and perform
rooted atomic replacements. Codex retains offsets and synchronizes only matching
SQLite projections in a transaction with rollback. Claude independently parses
JSONL and preserves uuid/parentUuid/sessionId/tool links and offsets. Reparse or
linked paths and uncertain projections fail closed. Resume exactly the same
thread and original chat without sending work. Honor explicit pauses, stops,
provider/workspace changes and remaining total execution counts (maximum 999).

Codex retry projection matching recognizes only native/API message-type casing and
an API-only null UserMessage.clientId. All content, identifiers and unknown fields
must otherwise match, with lossless JSON numbers. Edit the projected record itself
to retain its API shape; do not replace it with the differently serialized mirror.

Fresh recovered input needs a live fresh-runtime capability plus a durable
pre-dispatch claim, not an assumed missing-rollout negative. Native input receipt
is independent of model completion. Pending uncertain delivery retains context
and original ID; stop queues rather than repeatedly reinjecting snapshots.

Tests cover both native formats, 500 failures then success, unknown/partial/tool
records, scoped projections, exact backups, offsets, rollback, setting CAS,
cache isolation, real Feishu callbacks and original-chat receipts. Linux and
Windows overlay regressions prove behavioral failures without altering source.
Cleanup notices distinguish native-success verification, per-thread backup quota,
actual disk space and maintenance-receipt failures. Existing retired/untracked
chains are never recreated retroactively by searching logs or retry keywords.

## Local History Synchronization

Ordinary same-thread continuation sends only the current input and resumes native
history. The bridge's local History is separate: /history prefers it, token
estimates use it, and recovery/handoff exporters may use it as a fallback. Native
cleanup alone must not be described as synchronizing these local records.

While retry cleanup is enabled, record optional stable local input IDs before
dispatch, including FIFO/drain and automatic retries. Bind their exact content
digests and the matching terminal assistant record to the immutable checkpoint.
Neither IDs nor provenance enter model prompts. Legacy History without IDs and
legacy checkpoints without local references remain readable and protected.

An adapter returns local edits only for records actually changed by committed
native cleanup, never mirrors, refused projections or rolled-back replacements.
Remove only the referenced automatic local input. Shorten/remove an assistant
failure only when its exact local content digest matches the changed native text.
Keep original requests, every successful-turn record, identical manual input,
useful partial work, compacted/recovered envelopes and unknown entries. Ambiguous
IDs, conflicting references, wrong chains and changed content fail closed.

Persist the adapter-authorized edits in the committed maintenance receipt, then
apply them and remove that receipt in one existing session-store transaction.
Failed local persistence retains the committed receipt and restores prior History
without dropping concurrent appended background output. Pause automatic work on
actual receipt I/O failure; synchronization never changes counts or resumes work.
The scoped/admin/idle `/queue cleanup settle <id>` action retries local metadata
only and does not invoke an agent or native cleaner. Repeated clicks are harmless.
Report native cleanup and local synchronization outcomes separately. Forgetting a
receipt still discards metadata only, with no history or backup changes.

Required coverage includes exact preservation, persistence/reload, missing and
already-applied edits, concurrent append rollback, failed commit then metadata-only
settlement, wrong scope/actor/selection, both native adapters and rendered Feishu
callbacks. A real Engine journey must show failures followed by success, cleaned
/history, preserved accounting/native identity and a subsequent prompt containing
only the new input. Already-cleaned historical chains without local references
are not retrospectively guessed or claimed repaired by this mechanism.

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
real output or tools. Retire a settled chain even if cleanup was refused.

Reuse an incremental native prefix SHA-256 state within one runtime and rehash
only the newly appended tail. Final settled-prefix verification is a single
ordered pass. Replacement, truncation and ambiguous prefixes remain fail-closed.
Before automatic backup creation, check the 512 MiB directory budget including
Codex projection journals. Refuse growth rather than deleting older evidence.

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

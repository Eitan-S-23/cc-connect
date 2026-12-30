# Context Maintenance Contracts

## Capabilities And Identity

Core uses optional context cleaner, native maintenance starter, history receipt
and exhaustion classifier interfaces. Never import adapters into core or hardcode
platform/agent names. Native maintenance requires an exact saved ID, no ordinary
work prompt and no new-thread fallback. Keep selected provider, workspace, mode,
permissions and injected source-chat environment. Closing a runtime must affect
only its matching conversation and must settle before editing or resuming.

## Delivery And Error Barriers

Snapshot acceptance is distinct from model completion and Send success. Persist
receipts by native thread/digest; reconcile uncertain input against native history
before ordinary, queued, retry and wake sends. New envelopes include digest and
byte length so nested history and quoted current requests cannot be confused.

Confirmed context exhaustion installs a persistent original-thread barrier before
the turn unlocks. Pause saved/in-memory queues, retries and automatic parent wakes.
Retain child results; never acknowledge them before actual permitted dispatch.
Commands remain usable and PS reports the specific pause. Other conversations and
explicit user pauses are unaffected. Repair alone does not resume work. One
explicit continuation keeps queues paused; explicit queue resume is sequential and
maintains the original chat routes. Repeated exhaustion resets repair readiness.

## Cleanup

Analysis is read-only. Confirmation pins actor, selection, native ID, expiration
and rollout/projection revision. Remove only recognized exact duplicate bridge
envelopes and structured/corroborated failure-only records. Keep the first copy,
actual user requirements, valid results, tools and unknown fields. Preserve IDs,
turn records, byte offsets and projection boundaries. Back up before writes; use
an exclusive rooted atomic rollout replacement and a scoped SQLite transaction.
Refuse unexpected update triggers, ambiguous/indexed text, shared parent history,
unsettled projection and linked/reparse paths. A failed rename/commit restores both
stores and retains backup evidence. Never modify configuration or another thread.

Session creation metadata distinguishes new, existing-native, side-run, recovered
copy and handoff copy; native ID rebounds are diagnostic, not invented fork links.
It is not evidence of absent external incoming references. Zero-byte unrelated
rollouts have no current parent reference and may be skipped; unreadable nonempty
headers and real history_base references still block in-place repair.

## User Interface

All maintenance buttons require independently verified clicker and chat route.
Old selection tokens and previews cannot target a different conversation. Long
buttons have their own row. Help and command registration include /clean-context;
all new text has EN, ZH, ZH-TW, JA and ES translations. Disabled/admin checks apply
to typed and clicked commands, not only to rendered buttons.

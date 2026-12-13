# Display Mode and Completion Time

## Interfaces

- `/display [legacy|rich|reset]` and authenticated `act:/display <mode>`.
- `ProjectStateStore.SetCardMode(string) error` persists before publication.
- `Engine.effectiveCardMode()` resolves project override then configured mode.
- `composeCompletedRichStatusFooter(start, completed time.Time, ...)`.

## Contracts

View follows disabled-command policy. Changes require a verified nonempty
administrator identity. Callback identity is the clicker, never the card owner.
Switching is project scoped, survives restart and does not cancel the active
agent/retry. Each turn snapshots its mode; queued turns take a new snapshot.
Failed persistence preserves the last setting. Reset follows config again.

The final successful result captures a single timestamp. Rich final/overflow
cards use it for duration and absolute time. Legacy and streaming cards do not
gain a completion timestamp. Disabled footer suppresses it. Default timezone
is UTC+08:00; global/project completion_timezone supports IANA/UTC/Local and is
validated. Failed/stopped results must not look successfully completed.

Completion time is additive. Reported input/output, cache-read/cache-write and
context-window usage must remain in the final rich footer. Zero cache counts
remain visible; they must not select the legacy fallback and discard reported
metrics. Only sessions without a usage snapshot use the legacy fallback. An
unknown context window does not suppress token counts or invent a percentage.

Terminal attention notifications may append a localized "View this work card"
link through the optional WorkCardLinker capability. The receipt belongs to the
exact turn; queued turns reset it, and fallback final sends replace it. Never
look up a global/latest card. Only successful completion or error notices include
the link; blocking alerts retain their existing behavior. Missing metadata is
best-effort within 1.5 seconds and must not suppress the independent real mention.
The messaging adapter uses the official create/reply message link or a bounded
metadata lookup; no guessed message-ID URL or arbitrary external link is allowed.

## Validation

Test project isolation, restart/reset, storage failure, disabled/unauthenticated
callbacks, cross-midnight offset, repeated rendering and legacy/rich event
delivery. CUJ opens the card, switches, reloads state and switches back.
Final-card regressions cover cache hits, cache misses, a zero cache-write count
and an unknown context window together with elapsed and completion time.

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

## Validation

Test project isolation, restart/reset, storage failure, disabled/unauthenticated
callbacks, cross-midnight offset, repeated rendering and legacy/rich event
delivery. CUJ opens the card, switches, reloads state and switches back.

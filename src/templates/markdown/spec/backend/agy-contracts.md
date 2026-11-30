# Antigravity Adapter Contracts

## Scope

Applies to Antigravity model and reasoning discovery and conversion of an Agy
subprocess into CC-Connect session events. No live CLI or credentials are needed
for the default regressions.

## Interfaces

- `RefreshModels(ctx)` returns a complete catalog for the effective provider.
- `RefreshReasoningEfforts(ctx)` populates `AvailableReasoningEfforts()` only
  with verified choices for the effective model and provider.
- `Send(...)` streams `core.EventText`; its reader emits at most one terminal
  event on the same `Events()` channel after the process has been reaped.

## Contracts

- Use the same effective `GOOGLE_GEMINI_BASE_URL` and API key as a turn. Agy's
  `models` command reports the native catalog, not a custom provider's catalog.
- Probe `--model <id> --effort <level> -p /effort` with JSON output. Accept only
  zero-turn evidence. A rejected `max` can advertise a concrete level list;
  generic errors are not evidence. A saved, unverified level needs only its
  own probe. Discovery does not change the selected model or reasoning level.
- Pass the resolved model ID in `--model` on both fresh and resumed turns, not
  the display alias or the provider's default when a model was selected.

| Condition | Required result |
| --- | --- |
| Complete catalog from the effective source | Replace the previous discovered list |
| Malformed/incomplete catalog or failed probe | Return an error without replacing cached data |
| Clean turn completion | One `EventResult` with `Done: true` and the conversation ID |
| Nonzero exit | One `EventError` with stderr or exit detail, no `EventResult` |
| Unexpected stdout read failure | Cancel/reap the child, emit only the read error |

## Regression Points

Run `TestAgyRefreshUsesActiveProviderCatalog`, `TestAgyCatalogFailureLeavesNoPartialModels`,
`TestAntigravityCatalogAndTurnFlags`, `TestAgyTurnEmitsOneTerminalEvent`, and
`TestAgyStdoutFailureStopsChildAndOnlyReportsError`. Wait for the reader before
counting terminal events; seeing `EventError` first does not prove there is no
queued success. `TestAgyNativeEffortContract` is opt-in and uses a copied CLI,
an isolated profile and a synthetic endpoint, not a running bot.

Wrong: emit an error, then emit a result to signal cleanup. Core can treat that
result as a second, successful turn and announce `Done`. Correct: complete
cleanup independently and send the one terminal event that describes the turn.

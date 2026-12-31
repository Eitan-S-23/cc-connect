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
- `GetContextUsage()` returns a locked copy of actual reported usage or nil.
- `RelayExecutionPresets()` advertises full access only without wrapper args;
  `NewRelayExecutionAgent(full)` creates a separate adapter and fresh conversation.

## Contracts

- At the invocation boundary, `routeModel` preserves explicit schemes and native
  names. For an effective custom API endpoint, query installed Agy's API-mode
  native `models` catalog using session-only settings, separately from Provider
  `/models`. Native aliases absent from that catalog receive a zero-turn
  `/effort` validation. Only its structured unrecognized-model rejection permits
  `gemini-api://` prefixing. Do not retry an executed turn with another route.
  Cache by effective command and executable identity; refresh invalidates the
  cache. Coalesce native catalog queries and serialize unknown-name validation.
  Keep the last good same-identity catalog on errors, and fail visibly if none
  exists. Selected/displayed models and original conversation IDs stay intact.
  Fresh/resumed sessions and reasoning probes use the same normalization.

- Use the same effective `GOOGLE_GEMINI_BASE_URL` and API key as a turn. Agy's
  `models` command reports the native catalog, not a custom provider's catalog.
- Map the active provider's nonempty `BaseURL` to `GOOGLE_GEMINI_BASE_URL`
  unchanged, just as `APIKey` maps to `GEMINI_API_KEY`. Ordinary `/provider add
  <name> <api_key> [base_url]` must work without JSON or duplicate `env` entries.
  Explicit provider `Env` overrides these fields, and session env overrides
  provider env. Empty fields preserve the configured/inherited fallback. Never
  append `/v1`, mutate the parent environment, or retain the previous provider's
  address after switching or clearing. Model refresh and reasoning probes use
  the same precedence as new and resumed turns.
- Probe `--model <id> --effort <level> -p /effort` with JSON output. Accept only
  zero-turn evidence. A rejected `max` can advertise a concrete level list;
  generic errors are not evidence. A saved, unverified level needs only its
  own probe. Discovery does not change the selected model or reasoning level.
- Pass the resolved model ID in `--model` on both fresh and resumed turns, not
  the display alias or the provider's default when a model was selected.
- Run turns with `--output-format stream-json`. Read `conversation_id` from
  this subprocess's `init`/`step_update`/`result` records and publish it before
  completion, including failed turns. Never select a conversation by scanning
  a shared directory or its most recent file: native Agy uses SQLite state under
  `antigravity-cli`, not the Gemini JSONL layout.
- Forward `agent_response.text_delta` once; the final `response` supplies only
  an unstreamed suffix. Reap the process before the single terminal event. A
  structured ERROR, truncated stream or mismatched conversation cannot become
  success just because the exit status is zero. Preserve identity on errors so
  user and relay retries both resume the same conversation.
- Own stderr's read handle with `os.Pipe` rather than `Cmd.StderrPipe`:
  `Cmd.Wait` closes its own pipes before a slow scanner necessarily consumes
  the final diagnostic. Close the parent's write handle immediately after
  startup, reap the CLI, then await the scanner. A descendant holding stderr
  may delay completion only for the command's bounded wait budget (one second
  by default); close that reader and reject unconfirmed clean completion.
  Preserve captured diagnostics and conversation identity on nonzero exit.
- Native `step_update` tool frames carry `step_index`, `state`, `tool_name`, and
  `tool_info`. Emit one ToolUse and one terminal ToolResult per index, including
  terminal-only frames. Retain failures/output; do not fabricate thinking text.
- Usage is optional. Preserve reported zero cache counts, but never invent a
  context-window size or convert an absent report into zero usage.
- Hook commands must match the native platform shell. Windows uses double-quoted
  cmd.exe paths, never POSIX single quotes. Reject unsafe executable-path
  expansions before starting the turn; preserve Unix quoting and user hook files.
  Loaded hooks are not proof of execution: verify question delivery and nonempty
  answers separately.
- Full-access relay clones retain provider/model/effort and reject resume wrapper
  arguments; StartSession ignores the normal inbox's conversation ID. Daily mode
  stays unchanged. Plan mode is not advertised as an enforced readonly sandbox.
- Resolve the effective `HOME`/`USERPROFILE` from the same ordered project,
  provider and session environment used to launch Agy. Use that home for the
  permission-hook config overlay, session registry/list/delete paths, global
  memory, commands and skills. An isolated project must never fall back to the
  daemon user's `.gemini` profile for these operations. Project creation copies
  Provider/model settings but does not copy personal OAuth credentials; Agy
  authentication must come from the new project's own Provider environment or
  an explicit login in that project home.

| Condition | Required result |
| --- | --- |
| Complete catalog from the effective source | Replace the previous discovered list |
| Malformed/incomplete catalog or failed probe | Return an error without replacing cached data |
| Clean turn completion | One `EventResult` with `Done: true` and the conversation ID |
| Nonzero exit | One `EventError` with stderr or exit detail, no `EventResult` |
| Unexpected stdout read failure | Cancel/reap the child, emit only the read error |
| Repeated tool step frame | No duplicate tool activity |
| Tool ERROR before ACTIVE | One start plus the actual failed result |
| Reported usage lacks context capacity | Show usage without an invented capacity |
| Relay requests readonly/workspace | Reject unsupported policy |

## Regression Points

Run `TestAgyRefreshUsesActiveProviderCatalog`, `TestAgyCatalogFailureLeavesNoPartialModels`,
`TestAgyProviderBaseURLReachesTurnAndReasoning`,
`TestAntigravityCatalogAndTurnFlags`, `TestAgyTurnEmitsOneTerminalEvent`, and
`TestAgyStdoutFailureStopsChildAndOnlyReportsError`. Wait for the reader before
counting terminal events; seeing `EventError` first does not prove there is no
queued success. `TestAgyNativeEffortContract` is opt-in and uses a copied CLI,
an isolated profile and a synthetic endpoint, not a running bot.
Also run `TestAgyStderrRemainsReadableAfterProcessExit` and
`TestAgyInheritedStderrDoesNotBlockTurnCompletion`. The stderr ownership test
must fail with the previous `StderrPipe` implementation, and repeated terminal
event tests must pass on both Linux and Windows.

Wrong: emit an error, then emit a result to signal cleanup. Core can treat that
result as a second, successful turn and announce `Done`. Correct: complete
cleanup independently and send the one terminal event that describes the turn.

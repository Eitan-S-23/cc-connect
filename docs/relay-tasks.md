# Reliable relay tasks

This branch adds durable task results to live relay. Enable `/relay on`, register
the target's private inbox with `/bind here`, and bind the source with `/bind b`.
The existing group relay behavior remains available when live relay is off.

From the source agent's shell:

```sh
cc-connect relay send --to b "Review this change"
cc-connect relay pending
cc-connect relay query TASK_ID
cc-connect relay stop TASK_ID
cc-connect relay ack TASK_ID
```

The commands use the existing injected project/session/data-directory values.
A wait timeout returns the same task ID; it never stops or resubmits the task.
Completion is saved before either chat is notified. A busy source can receive a
notification without interrupting its model. Failed chat delivery retries with
persisted backoff (up to 256 seconds). A lost platform receipt can cause a
duplicate notification. Results expire after seven days; the journal permits
10,000 retained tasks. Expiry never clears active-generation replay watermarks.

The query response distinguishes execution state, `source_received`,
`source_chat`, `target_chat`, `tool_returned`, and `model_read`.
Returning through the local tool is not proof that the model processed it.
After actually reading the result, the model can call `relay ack`.
Notifications alone never mark it read or resume an ended model turn.
Continue in the original chat and ask the agent to query the task ID or its
pending results.

On restart, tasks accepted but not dispatched become `failed_before_exec`;
tasks that might have reached the agent become `unknown`. Neither is retried
automatically. Querying an absent or expired task does not establish that it
never executed.

Stopping a delegated task retires its underlying agent session because current
adapter event streams cannot reliably attribute late, untagged events to a
cancelled turn. The next conversation resumes using the normal session policy
after teardown. Old task IDs cannot stop later human conversations. A stop
request is not a rollback, and an unconfirmed stop is recorded as interrupted.

SQLite uses WAL and synchronous FULL in a restricted data directory. A failure
to persist an execution result stops new admissions and never re-executes the
operation to reconstruct its answer. Filesystem loss and restoring a machine
snapshot cannot provide exactly-once side effects.

For instance pairing and files, see [the implemented walkthrough](relay-peers.md).
Text notification and artifact attachment delivery have independent persistent
status and retry counters. Each delivered artifact ID is recorded; an ambiguous
platform receipt can still duplicate that file. Large result text is transferred
in bounded, hash-verified chunks before source receipt is acknowledged (journal
limit: 16 MiB per result, with explicit truncation/error state above that limit).

Inputs are staged before admission into the target working directory; expired
staging copies are removed with their snapshots. Files and task records have
independent seven-day retention; expired queries return an explicit unavailable
error. Unknown records are not evidence that an operation never ran.

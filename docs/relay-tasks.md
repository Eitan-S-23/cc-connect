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
Chat notifications do not mark results read. After a wait timeout or an
explicit `--async` send, the journal separately schedules a continuation in
the original source conversation. It waits for idle, checks the current
binding, workspace and thread, and groups up to eight results per turn.
No automatic continuation runs for a manual composer submission, a completed
synchronous tool return, an unknown outcome, a stop request, or a changed
conversation. Use the task card to inspect an interrupted continuation.
The receipt records admission, not model acknowledgement. A running agent can
ask up to five clarification questions per task. The CLI waits up to ten
minutes per question. A clarification can never approve a tool.

When a worker returns while its delegated children are still running, the
parent task stays in waiting_children. The chat is released, while review
and stop-tree requests keep using the original authority and bindings. The
upstream result includes the parent's report and the outcome of asynchronous
children. A child failure interrupts the parent. Child transcripts and files
are not copied into an ancestor's report. Failed turns preserve partial
assistant output for their direct supervisor.

## Live task supervision

Live dispatch intersects the source mode, inherited task ceiling, binding,
requested limit and receiver policy. The task form defaults to inheritance.
Use `--limit readonly` or `--limit workspace` to narrow an assignment.
For a local target, `--workspace <relative-dir>` selects an existing directory
under the target project's configured workspace. The target resolves symlinks
and rejects paths outside that root. Workspace selection requires a readonly or
workspace execution boundary; full-access tasks cannot select another directory.
Unknown source modes default to read-only. A receiver unable to enforce the
requested isolation rejects the task. Both peers need the supervision protocol.
An adapter's own automatic actions remain subject to its native policy.

Claude default/auto/acceptEdits sources can delegate through an approved full
binding without enabling YOLO, including when the daemon runs as root. Here
full retains the receiver's native permission checks; it does not grant an OS
sandbox or auto-approve tools. A default-mode Claude supervisor sends additional
tool permission requests to the verified root-chat administrator rather than
approving them with a model. Explicit readonly/workspace requests still reject
receivers that cannot enforce them. Plan/dontAsk sources remain restricted.

When a worker requests permission or asks a structured question, the source
uses a separate restricted review session with its configured agent and the
task instructions. Codex and Claude Code implement this capability. Review
uses model tokens. Include constraints in the assignment. The supervisor
can approve once, approve identical calls for up to four minutes in this
task, deny with a reason, or escalate through active parents. Only the
original administrator in the root chat can resolve a human review. Invalid
decisions, timeouts and revoked bindings cannot grant access. Review IDs,
decisions and timestamps are recorded separately from ordinary answers.
Reviews expire after four minutes. In-flight reviews do not resume after a
restart. The receiving agent sends the specific request to the supervisor,
so use trusted bindings and keep secrets out of requests.

```sh
cc-connect relay send --async --to b "Review the tests"
cc-connect relay ask TASK_ID "Which test group?"
cc-connect relay answer TASK_ID QUESTION_ID "Core only"
cc-connect relay steer TASK_ID "Also check the form handler"
cc-connect relay reassign FAILED_TASK_ID c "Review the remaining test changes"
cc-connect relay stop-tree TASK_ID
```

Reassignment creates a fresh attempt with explicit remaining work. Verify
partial effects first. Never resend an uncertain submission automatically.
Tree stops use the original routes and permissions. Verify descendant states
separately, particularly across disconnected or older peers.

On restart, tasks accepted but not dispatched become `failed_before_exec`;
tasks that might have reached the agent become `unknown`. Neither is retried
automatically. Querying an absent or expired task does not establish that it
never executed.

Stopping a delegated task retires its underlying agent session because current
adapter event streams cannot reliably attribute late, untagged events to a
cancelled turn. The next conversation resumes using the normal session policy
after teardown. Old task IDs cannot stop later human conversations. A stop
request is not a rollback, and an unconfirmed stop is recorded as interrupted.
When an explicit stop cancels the worker's normal reply, the receiving journal
records `target_chat` as `suppressed`. Restarting does not resend that reply.
The source still receives the task status. Actual failed sends remain retryable.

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

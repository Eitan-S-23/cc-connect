# Live Delegation

## Scope and Interfaces

- `RelayManager.Send(ctx, RelayRequest)` snapshots live/legacy mode at dispatch.
- `/relay [on|off]` changes the shared manager's persistent instance-wide setting.
- `/bind here` registers a verified private inbox; `/bind <project>` in live mode
  pins the source project/session to that registered target inbox.
- `PrivateChatDetector.IsPrivateChat(replyCtx)` uses trusted platform metadata.
- `Session.TryLock`, `Session.tryLock(true)` and `relayActivity.reserve` share
  admission accounting across normal, workspace and side session managers.

## Contracts

Default off preserves legacy bindings and request-response execution. Runtime
settings live in `relay_live.json` in the configured data directory, separate
from `relay_bindings.json`. Copy/persist/publish prevents a failed write from
changing runtime state. A saved explicit off overrides a config default on.

Both inbox registration and private binding require authenticated administrators.
Feishu open IDs differ across applications: verify the actor independently in
each bot; do not equate open IDs between apps. Card clicks use the clicker's
identity, never the card owner's. Changing an inbox invalidates incoming links.

The restricted local peer-management socket also supports `bind` and `inbox`.
These require explicit project-administrator authority, enabled bind/relay
commands, an existing session for that project and a reconstructable platform
route. They do not create guessed sessions. Local OS administration explicitly
selects the route; chat callbacks still require their private-chat metadata.
Binding retains the authenticated peer's target/inbox-generation checks.
Tests must deliver a task through the new binding and reject unknown sessions,
unknown platforms, empty/non-admin actors and disabled commands.

Feishu/Lark lifecycle callbacks must report `dispatchPlatform()`, the exact
platform object registered with the engine, for both readiness and unavailability.
Interactive cards wrap the base platform; reporting the base object creates a
different readiness-map entry and makes an online bot fail live relay admission.
Shared WebSocket members, late joiners and reconnects obey the same identity
contract. Keep readiness checks intact so disconnected targets remain rejected.

Live dispatch reserves the entire target project only when no activity exists.
Normal session locks and old relay calls participate even while the switch is
off, so turning it on cannot hide existing work. Teardown holds activity until
its completion; unsafe process state rejects admission. Rejection never queues
or cancels. Accepted tasks use the target's normal output path and permission
policy, not legacy auto-approval. A final-turn callback returns only the
delegated result, before any later queued user turn changes routing.

Current-conversation delegation must preserve a saved agent session ID. An
invalid workspace/session, unsafe resume, or failed resume terminates the task
with an explicit error. Do not clear the ID or retry with a fresh conversation.
An inbox that has never acquired an agent session may initialize its first one.
Ordinary chat and explicitly isolated restricted tasks retain their own policy.

Child dispatch snapshots the original user's message ID only from the current
actor-owned native runtime. Keep this optional anchor in the source-side journal,
never in a remote Request. Completion, question and idle-review wakes restore it
without inventing a platform message or changing the source chat/conversation.
Legacy tasks without an anchor remain steerable while their actor-owned native
runtime matches the busy source Session. Queue-to-PS confirmation pins the lock
generation and daemon start, rechecks runtime identity before delivery, and never
consumes a rejected preview. Stop, session switch, permission/question waits and
duplicate/stale confirmations retain their existing rejection behavior.

Both typed `/new` and the new-session card close the old execution and select
a separate empty session record. Preserve the old backend ID, history and
Provider choice so listing and explicit switching still work after restart.
Do not clear the old record as part of creating the new one. `/cancel` retains
its separate explicit discard semantics.

Claude validation, listing, deletion and history lookup must use the child's
effective session store: inherited environment, project environment, active
Provider environment, then injected session environment. CLAUDE_CONFIG_DIR takes
precedence over the platform home variable; relative paths resolve from the
agent work directory. Never fall back to the supervisor's store after an explicit
project store fails. Session paths remain scoped to the current workspace.

The project reservation covers target notification delivery, but the session
lock is acquired only after delivery succeeds. During delivery, new user turns
receive a busy response rather than entering a queue with no processor.

The relay caller's timeout stops waiting, not execution. B keeps its reservation
and output path. Mode changes do not cancel or reroute an accepted task.
External CLI processes are outside the instance's activity accounting.

Claude's default/auto/acceptEdits source policy permits ordinary delegation into
the receiver's native permission checks; it is not a readonly OS sandbox and is
not a grant to blindly approve tools. `RelayToolReviewAutomatic` independently gates
supervisor model review and task-scoped identical-request reuse. Default, auto and
acceptEdits Claude supervisors review exact authorized requests in their original
native conversation, without changing their native modes or spawning a separate
reviewer. Busy conversations receive structured supplements; idle conversations
are locked and resumed early. Decisions use an authenticated task/request-scoped
review operation, never a free-text "allow". Unsupported live steering waits for
idle; unavailable/invalid original conversations escalate rather than starting a
new thread. Only an ambiguous or
user-dependent decision escalates to the verified root-chat administrator.
Unavailable or invalid reviewers also escalate, never implicitly approve.
Human escalation uses the existing blocked/mention notification settings.
An authenticated administrator may explicitly allow tools for the current
collaboration session. This in-memory grant pins source/target conversations,
activation, native threads, working directories, modes and binding/preset/ceiling;
cross-instance grants are limited to the current task tree. Questions are never
auto-answered, and every use still enforces current supervisor and execution
authority. Restart clears grants. Explicit task ceilings, plan/dontAsk,
revocation, parent ceilings and unknown-agent fail-closed policy remain intact.

An explicit normal-chat Allow All also covers delegated tool requests within
the same source native conversation/mode/workdir and existing outgoing bindings.
Publish it only after the native permission response succeeds. Legacy approveAll
state without this explicit provenance is not inherited. Questions still need
answers. Durable review_audit and structured logs record actor, source project,
conversation, request, decision and originating grant without tool arguments.

An adapter may explicitly advertise verifiable native unattended-tool consent.
At admission, snapshot that existing source mode (not a mere full delegation
ceiling) in private source-side task provenance. Do not transmit it in wire
requests or synthesize a human Allow All. Before each use recheck the exact
source/target native identities, workdirs, modes, binding, ceiling, execution
boundary and daemon generation. A registered descendant may inherit only its
active parent's still-valid provenance; its own saved YOLO mode cannot mint
authority absent upstream consent. Restrictions and sensitive-input filters
still win. Target Claude remains root/default. Native questions always require
an actual original-main answer. Audit source-mode versus user-session origins,
including original project, conversation, mode and grant ID. Restart invalidates
the snapshot even if an outgoing remote task is still awaiting its result.

The review privacy filter must distinguish ordinary authorization prose in a
delegated assignment from credential material. Bare authorization words and
hyphenated authorization-inheritance headings remain reviewable. Authorization
header/assignment values, including quoted/nested JSON forms, and actual token
patterns stay blocked before either the original main or inherited consent can
consume a request. Do not avoid this boundary by renaming acceptance prompts.

Native permission replies must be explicit short decisions, optionally addressed
with platform @mentions. Ordinary assignments, quoted command/JSON examples,
negations and conflicting choices cannot select Allow or Allow All. Such normal
messages retain the normal busy-queue path while the original request stays
pending. Native questions still accept free-form answers. Invalid permission
callbacks remain callbacks and must not become model instructions.

Every native Claude spawn must explicitly pass the selected permission mode,
including default, on fresh, resumed and wrapped invocations. Omitting the flag
can select native auto even while the bridge reports default. Never repair this
mismatch by changing persisted settings, users or delegation grants. Root YOLO's
existing explicit downgrade remains separate from a selected default mode.

Local restricted task workspace selection resolves from the receiving context's
actual agent/configured directory, never an empty path or daemon working dir.
The selected real directory must remain inside that root. Failed selection leaves
a failed-before-execution terminal record and releases the project reservation.
Local receipts persist the effective execution directory and boundary, not only
the directory requested in the prompt.
If the receiver explicitly advertises that a requested restricted boundary is
unsupported, reject before constructing a workspace adapter. Do not replace the
capability error with missing CLI/configuration errors from an unnecessary clone.
Keep the failed-before-execution task and release its reservation.

## Failure Matrix

| Condition | Outcome |
| --- | --- |
| Unknown/group chat registration | Reject |
| Missing inbox, binding, source or target | Reject without running |
| Non-admin/disabled binding | Reject |
| B busy, permission pending, stopping | Reject without queueing |
| Two concurrent dispatches | Exactly one may reserve |
| Target send fails before start | Release reservation, do not run |
| Setting persistence fails | Previous runtime setting remains |
| Waiting expires | Accepted/still-running receipt; B continues |
| Switch off during execution | Existing target output continues |
| B changes inbox | A must bind again |

## Cross-Instance Pairing Contracts

- Pair identity is the authenticated node key. Alias/project capabilities from
  probe results are signed; unverified invitation metadata cannot label a peer.
- `ManagePeer` is a protected local management entry point. IM callbacks never
  receive its instance-administrator bootstrap capability. Instance authority
  requires an exact project/platform/user tuple and that project's current admin.
- Project permissions are additive by source/target scope; explicit deny wins.
  Snapshot instance grants retain approved project sets; future-project inheritance
  is explicit. Reciprocal grants are installed only from the confirmed scope set.
- Forms, requests and notification receipts use commit-before-publish journal
  writes. A failed write must retain the previous runtime state and recoverable input.
- Invitation, form and approval deadlines are distinct. Terminal request records
  are retained for old-card lookup, not deleted as soon as approval succeeds.
- Pending requests use per-target single flight and bounded attempts/failures/time.
  Cancellation stops local attempts immediately, synchronizes at most four times,
  and cannot revoke a peer already approved before the cancellation.
- Both outgoing outcomes and incoming approval cards have per-state delivery
  receipts and at most five attempts. A stale pending notice cannot replace a
  terminal receipt. Delivery and peer/task/model completion remain separate facts.
- Entry discovery reads the daemon environment. Cloud Studio proxy forms never
  request certificate/key files. Missing metadata must not silently select CA mode.
- `/display` is independent of relay; its runtime override is per project. The
  updater's authentication store is per daemon and must never flow into model text.

## Validation

Run feature tests, CUJs, full race suite, build/vet and cross compilation only
in GitHub Actions for this task. Feature branches upload review artifacts;
publication remains restricted to the existing release-tag gate. No local or
remote runtime deployment is authorized by a successful feature branch build.

# Managed Collaboration

## 1. Scope

Applies to `/relay manage`, native `/bind`, cross-instance binding control,
execution presets and the durable management journal. Existing live/legacy
transport contracts and the release-first gate continue to apply.

## 2. Signatures

- `RelayExecutionAgent.RelayExecutionPresets() []string`
- `RelayExecutionAgent.NewRelayExecutionAgent(preset string) (Agent, error)`
- `createBindingBatch(owner, selected, mode, preset, removals...)`
- `confirmBindingBatch(id, owner, cancel)` and `approveBindingEdge(id, owner, approve)`
- `binding_propose/status/cancel/commit`: `relayManagementWire{Generation, Intent, ID}`
- Intent identity: SHA-256 of batch, coordinator, source/target node/project,
  preset and expiry; clear `ID` before hashing.
- SQLite metadata: `relay_management`, schema `Version: 1`; binding effects
  carry the same `BindingID` / `ManagedID`.
- Receiver grant: `Scope{BindingID, Source, Target, Operations, Preset}` with
  the approved peer generation and `PermissionVersion`.

## 3. Contracts

The initiating project's submission is its consent. A -> B needs only B's
receiver approval; offering B -> A needs no further permission approval when
B has a verified inbox. Bidirectional submission combines these two rules.
`relayBindingIntent.ReceiverOffered` is included in the intent hash, omitted
when false for legacy compatibility, and valid only when Coordinator equals
Target.Node. Only the authenticated receiver/coordinator may originate it.
Confirmation snapshots the initiating receiver's actual inbox and peer grant
version; the source may adopt only its own verified administrator inbox and
an empty source binding. An existing restricted/different source binding is
never replaced by someone else's offer. Missing inbox confirmation remains
separate from permission consent. Third-party mesh edges retain both owners'
checks. Remote completion still requires an exact receiver execution grant.

Approval notices include only currently actionable, unexpired approvals for
their recipient. Old-notice actions open the latest approvals or explain the
processed/final/synchronizing state. `Requested` records a new confirmed local
intent or first authenticated received intent, not a background RPC retry.
`LastNotified` advances only on a successful new card; `RequestSeen` durably
consumes request events. A new same-content request after
`relay.approval_reminder_hours` (24 by default) creates one reminder with a new
delivery ID. Polling and old-card updates never act as a daily timer. Changed
new content notifies immediately; progress without a new request patches the
original durable message. Expired permissions are never revived by reminders.

File-sharing forms snapshot project catalogs and opaque inbox generations.
Source and provider labels always carry instance identity. The default root is
the provider project's effective directory in its verified receiving chat.
Project sharing requires the provider administrator; instance sharing requires
instance authority and selects one local directory. Current reader projects are
expanded explicitly; future projects are excluded. Read-operation grants are
distinct from the concrete shared roots and never grant task execution.

Instance sharing has an explicit entry. Each directory source is a single
project identity, selected separately from the multiple readers on that node.
In both directions, the local directory grants the remote reader set; the
remote directory request names the local reader set. Irrelevant fields are
ignored for a single direction. Previews and limits count actual directed
relations, not the cross product of two independent reader lists. The receiving
instance administrator still reviews the directory before any reverse grant.

Bidirectional sharing persists its local effect and a separate remote request.
Only the remote owner may review its actual local directories and approve its
side. Incoming requests are authenticated, scoped, bounded and idempotent by
original ID/content/generation. No private route or absolute remote root is
sent to the coordinator. Missing recipient inbox never causes guessed delivery.
Managed shares pin provider/reader inbox generations, so a replacement identity
cannot inherit old file access. Changes rotate the share revision; old handles
stay unusable even if a directory is later changed back.

The directory card offers only enumerated children, the parent and effective
project root. Browsing/preview changes no root. Confirmation checks the original
share value and current authority before changing or revoking exactly that root.
All native submission names are registered in IsNativeFormCommand. Tests cover
two-node independent approvals and actual reads, identity replacement, directory
preview/commit and stale handles, and instance-role restrictions.

`/relay setup` and the home instruction button create a durable, bounded setup
operation owned by the exact verified chat administrator. It pins the active
local and Agent session IDs, workspace, guide version and binding/peer snapshot.
The worker waits for the session lock and rechecks these fields before dispatch;
it never calls GetOrCreateActive or rotates the session. Engine startup uses the
same strict resume policy as full Relay, without falling back to a fresh session.
No memory file is written and no other project receives a model request.
Submitted operations from a previous process become unknown and are not replayed.
Only a real terminal Agent response containing the exact operation-specific
acknowledgement confirms reading; platform sends and synthetic events do not.
Setup turns bypass automatic retry because submission may already have occurred.
Validation covers command-to-Agent-to-status, duplicate/cancel buttons, busy
queues, changed sessions/bindings/administrators, missing histories and restart.

Current user-approved workflow (2026-12-07) supersedes the older full-session and
forward-only reuse rules below. Full collaboration resumes the receiver's active
conversation and keeps its tool policy. Only readonly/workspace retain isolated
execution; ordinary card dispatch rejects those old bindings until explicitly
changed. `/stop` in the verified receiver inbox resolves its active task, including
an isolated legacy task, without reaching another chat or clearing conversation ID.

Binding bulk edits select multiple targets and ONE operation with allow/block.
`DeniedOperations` is a durable source-chat restriction intersected with receiver
authorization, never an authority grant. Clearing read denial still requires a
concrete receiver-approved share. Query, Stop, input upload, artifact retrieval,
shared reads and automatic result delivery enforce the corresponding operation.
Blocking submit cancels active execution; editing query/read alone does not
invalidate an otherwise unchanged running conversation. Stop remains usable
independently of query permission and returns status without forbidden results.
Old full/blocked form submissions remain readable for compatibility.

The project bindings card separates outgoing execution, incoming reviews and
single-operation changes. In `both` mode, `reverse_preset` applies only to the
edge targeting the initiator and defaults to the forward preset. Preview each
edge with its own permission. Replacing an outgoing preset preserves local
blocks and uses the normal receiver approval path.

An incoming review binds the peer generation, permission version, exact grant
and overlapping limits to the preview. Apply all selected reviews atomically
in `peer_state`. A merged limit is local to its binding ID. Explicit denials
always win and only an instance administrator may raise an instance ceiling.
Changing a matching legacy limit invalidates the exception, even if the old
limit is later restored. Revocation removes only the selected receiving grant.

`relayBulkForm` snapshots owner, revision, offered IDs and binding/intent values.
Native multiselect pagination saves choices; confirmation rechecks authority and
saved state. Bindings modify one permission across selected targets or unbind
only those outgoing targets. Full/legacy enable preserves existing authorization;
restricted-to-full requests new approval. Blocking persists `Disabled` and a
change ID for recovery and requests cancellation through normal enforcement.

`instance_access` stores role grants, explicit revocations, requests and applied
form IDs in one copy/persist/publish record. Directory access and administrator
authority are distinct. Bootstrap remains local-OS-only; delegated role edits
require a current instance administrator. Each candidate is an exact configured
project/platform/user identity. No App ID substitution or wildcard promotion.

The protected local management `catalog` operation uses the same `projectCatalog`
as selection cards. It requires the exact project administrator, preserves local
directory roles and remote request/execute visibility, and defaults to this node.
It does not grant access or simulate a native client rendering result.

The real source of a repeated direction may reuse an effective earlier binding
from the same coordinator only after checking preset, exact owner route, inbox,
connection generation and receiver execution grant. Coordinators never inspect
private third-party routes. Source approval notices wait for this check. Reuse
does not replace binding IDs or infer authority for changed permissions.

Each directed edge requires the source's verified chat and the receiver's
independent approval or pre-existing compatible grant. The coordinator cannot
assign other projects' routes or see their private topology. All-to-all creates
exactly n(n-1) edges; a missing direct connection stays pending.

`updateManagement` copies, mutates, persists and only then publishes. Application
and cancellation share `managementMu`; never hold it during an RPC. Persist the
destination/generation before sending a proposal. Recheck source binding
snapshots under the actual binding lock before replacing a relationship.

Effect and journal storage are not one transaction. Recover a saved effect by
intent identity, including pending receiver acknowledgement. Never infer consent
from a notification or from a newly created session. Clean the exact receiver
grant on cancellation/expiry even if its ready checkpoint was lost. Do not remove
other grants or silently undo an already effective source binding.

Every receiver, including one which also coordinates the batch, resolves the
source's outcome before removing a possibly installed grant. The source may
have saved its binding while the receiver still shows pending. Expiry and late
rejection use the same transition. An authenticated late commit can complete an
unconfirmed cancellation only while the exact grant still exists. A confirmed
terminal receiver receipt removes only its matching ManagedID source binding.
Cleanup shares the journal lock with completion, so a stale cleanup snapshot
cannot remove a grant after another callback confirms ready.

Cancellation gets four attempts per connection/retry round, never an unlimited
poll loop. Exhaustion remains unconfirmed. Authenticated reconnect, explicit
resume, or the owner's retry button restarts a bounded round. Receiving a
terminal proposal also schedules the source's cancellation acknowledgement.
Unpairing a third-party coordinator preserves independent committed links and
their completion receipts; unfinished links still cancel at their real receiver.
Local durable effect recovery runs before network backoff and never reopens a
terminal edge. Preview edges cannot gain approval before batch confirmation.

A ready source with CommitPending is effective but its batch remains pending
until the receiver confirms completion. Cancellation receipts preserve that
effective source; status cards distinguish pending synchronization from done.
Completion RPC success is not a ready receipt: propagate receiver expiry or
rejection, and recompute batch readiness if a previously ready edge changes.

An existing matching grant makes retry idempotent. Otherwise a changed
permission version invalidates the approval, including remove/add ABA changes.
Old connections and delayed messages cannot act on a newer pairing generation.

Remote bindings are stored by stable project/node keys. Render the current peer
alias separately; legacy alias keys remain readable by their stored identities.
Alias reuse must not overwrite or select another peer's binding. Task forms
snapshot the remote destination and binding value, so a rename cannot redirect
an already opened form and a changed binding requires a new form.

Selected permission is an execution constraint. Restricted tasks create a fresh
adapter, private config and isolated session, then validate the backend policy.
Their synthetic `relay-execution:<task>` session cannot inherit normal inbox
command authority. Unsupported adapters/old peers reject the preset; no silent
fallback. Cancellation stays unconfirmed until actual process/remote evidence.

Query, stop, acknowledgement and artifact reads derive BindingID from the
stored task, never from the request's proposed replacement ID. Input transfers
carry the binding ID before admission. Exact operation guards cannot use a
different scoped grant for the same project pair after revocation. Project
discovery remains separately filtered; execution fences use execution guards.

Native form navigation submits current page values before rendering another
page. Owner and revision are verified again. Sensitive values are excluded from
ordinary drafts. Failed original-card updates may only resend to the verified
original route, with a stable delivery identifier and bounded retries.

Feishu private management cards survive process restarts. A missing in-memory
chat classification is unknown, not evidence that a private chat is a group.
Before dispatching an old Relay/binding/access/project/Provider-management or
update-auth card, resolve the callback's actual chat through the authenticated
IM chat API and require `chat_mode=p2p` for private authority. Never trust a
card's `private` field, saved session key or missing-context user-ID fallback.
Check actor/chat allowlists before querying; normal engine administrator and
form-owner/revision checks still run afterward. Cache only verified p2p/group/
topic classifications, coalesce concurrent lookups per chat, and keep lookup
failure retryable without submitting an action. A bounded asynchronous lookup
preserves the original-card result path, including delayed feedback. No model
turn, new inbox, permission grant or preliminary `/relay` message is needed.

`IsNativeFormCommand` is the shared exact command classifier in both Engine and
Feishu. Unknown form submissions produce visible rejection and never enter a
model turn. Test through rendered card -> Feishu callback -> ReceiveMessage;
testing the handler alone cannot catch a discarded Engine form.
Parameterized sharing review actions include exactly a valid request ID and
positive review revision. The shared classifier must recognize these bounded
actions so approve/reject/all/clear retain form identity and selected projects.
Test the rendered adapter callback and the Engine's form dispatch separately;
calling reviewSelectedSharingRequest directly cannot prove either boundary.

The instance selector precedes the project multiselect. Refresh/filter/paging
submit the current page before fetching; filtering covers the whole catalog.
Standalone instance changes cannot submit unsaved form values, so the card must
explain saving through Refresh first. Empty lists remain disabled selectors with
a visible cause. Selected missing projects remain removable unavailable options.
The native selector supplies its client search. New selection cards omit the
redundant Filter action; old submitted filter/search forms remain readable for
compatibility. Catalog paging and refreshing still reach the whole visible set.

The selection wizard now defaults to preserving directions between existing
members. Adding C to existing A/B requests only directions involving C (including
B <-> C in all-to-all mode). Explicit "request missing selected directions"
includes the old members for a separate preview. This supersedes the wizard
behavior below; direct batch APIs retain their explicit complete-scope semantics.
Missing recipient inboxes are visible in preview. Only the recipient's verified
administrator chat may confirm its inbox; a stale confirmation cannot replace an
already confirmed different route. No unrelated relationship is auto-approved.

Approvals group display-equivalent intents across batches while retaining each
original ID and snapshot for independent checks. Select-all is bounded by the
form's saved offered set; later requests are never included silently. Notice
receipts aggregate by verified owner, migrate old delivered batch receipts, and
skip reused edges. Pending-notice identity is the stable source, target/direction
and execution preset; batch IDs and connection generations do not create duplicate
requests. Cards list each directed project pair and its permission. Repeated
identical pending content is suppressed; a changed direction, project or preset
creates a new notice with a new delivery ID and does not update the old card.
Durable platforms use their exact returned message ID only for retries of that
same notice; fallback delivery stays on the verified original route. An uncertain
first send older than the deduplication window must not be automatically replayed.

The project-bindings card labels each direction's effective execution policy.
It uses the same grant/deny/ceiling evaluation as the executor. Bound but blocked
directions retain their binding identity and show the effective ceiling or deny.
Legacy empty generations are valid only when equal to the current peer generation.
Expired/reused journal entries cannot override the effective source binding ID.
The request selector says "Direction to request", never a current-state label.

Remote visible-page inspections are read-only, at most 20 pairs per peer, one
batched RPC per peer, with a two-second page deadline. In-flight identical calls
coalesce, completed results expire after 15 seconds, and Refresh bypasses completed
cache entries. Cache keys include peer generation, local permission version and
exact binding/preset/inbox snapshots; paused/offline/stale peers cannot use cached
confirmation. Execution always checks permissions again. Old/unreachable peers
remain unverified, never inferred one-way. Only a verified source response without
a reverse binding proves one-way. An exact current inbound operation grant gates
reverse metadata; no private routes or third-party project topology are returned.

`createBindingBatchRetaining` excludes only the initiating chat's unchanged
outgoing bindings, saved in `Retained`, from new approval edges. It never skips
reverse or third-party mesh edges. Confirmation validates retained snapshots.
Existing unsupported/legacy targets do not constrain new forward permissions;
new incoming directions still check receiver capability. The `auto` preset picks
the least supported common permission and shows it in preview before any effect.
An explicit readonly/workspace choice must never widen to full. Directory sharing
is a separate instance-admin `request` grant, not task/file permission.
Batch creation consumes the exact draft owner/revision in the same journal write.
The batch is its durable successor; a duplicate draft cannot create another batch,
and opening /bind afterward snapshots current bindings instead of stale Initial.

## 4. Validation Matrix

| Event | Required behavior |
| --- | --- |
| Source approves A -> B | No inferred B approval |
| Source binding saved, journal checkpoint fails | Recover same intent; restore receiver acknowledgement |
| Journal fails before confirming preview | Runtime state remains preview; no published approval |
| Coordinator is also receiver; source cancels | Accept only verified source/generation, clean this grant |
| Coordinator cancels after source committed | Preserve effective grant after source confirmation |
| Late completion returns expired/rejected | Reflect that terminal outcome, not success |
| Proposal expiry after a partial target write | Retire the exact grant even without TargetReady |
| Four failed cancel attempts, then resume/reconnect | Restart a bounded round; keep unconfirmed visible until a receipt |
| Receiver expires after source save | Confirm the source before deleting its grant |
| Unpair third-party coordinator | Preserve committed S -> T, cancel incomplete S -> T |
| Pending journal with saved effect and delayed Next | Recover effect before network backoff |
| Old approval on preview or terminal | Reject preview; never reopen terminal |
| Paired peer lacks submit/request capability | Do not disclose arbitrary project metadata |
| Broad sandbox returned for a restricted task | Reject before any model turn |
| Ordinary chat remains privileged | Isolated task cannot reuse its session/config |
| Duplicate compose/continue button | One durable dispatch/admission; no invented model-read receipt |
| Cron test sees result before MarkRun | Wait for locked durable completion before TempDir cleanup |

## 5. Cases

Base: two local projects approve a single directed relationship.
Good: three directly connected instances approve six edges independently and
exchange six task/results; retry and restart retain those exact identities.
Bad: A's approval binds B -> C, or a saved local binding hides a lost receiver
checkpoint and leaves the remote grant to expire unnoticed.

## 6. Required Tests

Run in GitHub Actions only. Batch tests cover all six network directions,
own-route approval, restart without invented consent, effect recovery, rejected
journal writes, receiver/coordinator cancellation and exact grant expiry cleanup.
Execution tests cover fresh sessions, escalation denial, artifact paths, policy
response verification and the real pinned Linux sandbox. Keep legacy tests,
full default/race/Windows suites, CUJs, lint/vet and six release builds.

## 7. Wrong vs Correct

Wrong: `state = ready` after finding a saved source binding, losing the pending
receiver acknowledgement. Correct: restore both the effect and its completion
protocol from the persisted intent before reporting convergence.

Wrong: skip cleanup because `TargetReady` is false. Correct: cleanup is keyed by
the exact intent, role and pairing generation; a false checkpoint can mean its
journal write failed after the grant succeeded.

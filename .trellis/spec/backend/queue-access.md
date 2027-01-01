# Native Queue Creation And Directed Access Notices

Queue cards expose Add task before their empty/filtered early return and outside
the selected item's controls. A creation form stores an immutable draft scoped
to project/platform/chat/actor/conversation, agent and workspace. Drafts are not
queue items and cannot block existing work. Confirm validates text, schedule,
total runs, interval and failure policy together, then consumes the draft and
inserts the item in one atomic queue write. Cancel only removes that draft.
Keep receipts until the 30-minute form expiry even after item completion. Bound
recent drafts to 256; never evict a live receipt to create more forms.

The queue file is a version-1 envelope with Items and Drafts. Legacy arrays/null
remain readable, and an ambiguous claimed item still restores as paused/unknown.
Do not downgrade a versioned active queue to an array-only reader. Task input IDs
are distinct from the exact original card message used for platform replies.
Native forms bypass ordinary prompt/hook processing and recheck active scopes.
Do not hardcode platforms in core or claim a Telegram native text form exists.

Instance access requests use a durable access-notify bulk form. Offer only exact
authorized instance-admin inboxes with reconstructable registered routes. Receiving
a notification must not require or create a model conversation. Select
one or more projects, not users from another App. Default selections are empty;
pagination saves the page without silently including future candidates.
Confirmation creates one request by form ID with the explicitly selected owners
and inbox generations. Duplicate confirmation is idempotent; a second pending
request for the same owner/role is refused. No notification selection grants a role.
An existing exact request is a receipt even if its receiver later becomes
unavailable. Concurrent duplicate creation must not advance access revisions or
invalidate pending approval forms. Persisting the form's applied state can be
retried independently after the request has already been saved.

Only the selected unchanged inboxes receive pending notifications. Changed or
revoked receivers produce visible unavailable/unsent state, never broadcast
fallback. Legacy pending requests without targets stay manually reviewable but
quiet. Every current instance administrator retains shared pending-list access;
any valid approval completes that single request, and stale approvals cannot
regrant it. Results return to the original applicant route.

Required Linux/Windows gates include empty/populated/filter layouts, before-submit
isolation, concurrent/restart/completed duplicate submits, write failure, stale
scopes, selected-only notification delivery, unselected-admin approval, revoked
or replaced inboxes, multiselect pagination and rendered Feishu callback-to-Engine
tests. The queue-access overlay restores each original behavior to prove the two
reported regressions fail before and pass after the change.

## Queue Pause And Notification Policies

The Runs form uses pause_on=error/success/never. Legacy Continue=false maps to
error and Continue=true maps to never; old failure=pause/continue submissions
remain valid. A real terminal EventResult with a nonempty normal response is
success. Error fields and fixed leading API error:/error:/Chinese error prefixes
are failures, including a terminal error after streamed progress. Empty, silent,
nonterminal, synthetic and cancelled results are not success. Read only the
current queue receipt and foreground event, never recent unrelated history.
An unknown result stays paused without consuming a run. When a matching condition
occurs, retain the remaining runs; exhaustion removes the item rather than pausing
a completed task. Manual pauses and protection holds still win. /ps success is an
input-delivery receipt, not a model completion for these policies.

Each item stores independent message and mention modes: inherited, off or custom,
with admitted/started/succeeded/failed/paused/completed event masks. Empty custom
selection disables that axis. Inherit preserves existing Notify behavior, including
its trigger, duration and silent-response gates; it adds no new lifecycle notices.
Explicit custom message events can override a disabled Notify. Mentions require
an enabled message; they never create another message themselves. Native form
feedback, admission cards, Agent output and necessary permission interactions are
not muted by these extra-notice settings.
Unsolicited background turns have no active queue execution receipt; clear that
receipt from their attention snapshot so the previous queue result cannot decide
their notification. Their existing global/heartbeat policy remains unchanged.

Creation and edit forms use the same mode/options and strict native multiselect
decoder. Save both axes atomically with the item revision. Running tasks may edit
counts, pause conditions and notifications without interruption. Creation pins the
agent/workspace; every mutation validates owner, chat, conversation and revision,
and dispatch revalidates the pinned agent/workspace. Reject stale forms and
unknown stored policies without dropping records. Default missing fields inherit.
Immutable value masks avoid slice aliasing across queue snapshots.

Queue terminal notices replace, not duplicate, ordinary terminal attention notices.
Resolve the current item's policy again after rate-limit and work-card waits. Keep
the exact task owner and original route. Proactive creation notices detach the form
reply handle. Publish paused/completed lifecycle events only after queue persistence;
completed includes failures and does not mean every run succeeded. Unknown outcomes
retain the legacy plain notice when inherited. A failed/uncertain notification never
changes the execution receipt, retries delivery blindly or replays successful work.
Manual pauses of waiting tasks notify immediately. Running tasks notify only after
the current turn settles, including already persisted manual or protection pauses.
A completed task never emits an extra pause notice.

Required tests cover all pause conditions, empty/error-prefix/synthetic/cancelled
outcomes, legacy arrays and forms, malformed storage, message/mention combinations,
in-flight setting changes, late policy rechecks, original-owner isolation, uncertain
delivery, native Feishu callbacks and a multi-action real Engine journey. Linux CI
overlays restore the old failure-only rule, permissive success interpretation,
global-only attention, stale background receipts and string-only form decoder to
prove failures before and passes after. Real Windows runs the same focused
contracts and full-suite gates.

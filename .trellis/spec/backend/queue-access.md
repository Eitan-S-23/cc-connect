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

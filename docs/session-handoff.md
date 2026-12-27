# Session Handoff

`/handoff` transfers a bounded, readable work-log snapshot to a project bound in
the current private chat. Local project names and `project@instance` remote
bindings are both supported. It is not a backend resume token or a task dispatch.

## Setup

1. Enable `/relay on` on both instances for a remote handoff.
2. Register the target private inbox using `/bind here`.
3. Pair the instances and approve the remote project binding through `/bind`.
4. Send `/handoff` in the source private chat to select a bound target, or use
   `/handoff project@instance`. An optional list number selects a recorded source
   conversation: `/handoff project@instance 2`.

Administrators, enabled handoff/bind/relay/history/recover commands, valid private
routes and an enabled `submit` operation are still required. No permission is
added by transferring a snapshot. Older receiving instances explicitly report
that an upgrade is required instead of silently falling back to another route.

## Consent And Safety

The target receives an invitation card with **Accept handoff**, or a text command
on platforms without cards. The invitation expires after ten minutes. Only the
addressed private-chat administrator can accept it, once. Accepting prepares and
switches to a fresh local conversation, preserves the previous one, and does not
execute any recorded task. The next user message supplies the actual request.

The source conversation is unchanged. The source instance receives an acceptance
receipt; a lost receipt can be reconciled against the target's offer status.

Remote transfers use authenticated peer connections, pinned binding identities,
pairing generations and inbox generations. Snapshots are limited to 128 KiB,
transferred in bounded chunks and verified by SHA-256 before an invitation is
sent. Duplicate chunks and commits do not duplicate invitations. Aborted and
consumed identities cannot create another session. Pending snapshots are held
in memory; a daemon restart requires a new invitation.

The receiver rechecks its permissions and asks the source to verify the original
binding before accepting. Unbinding, disabling `submit`, changing an inbox or
revoking a peer makes the old invitation unusable. Expired and revoked offers are
cleaned by a bounded worker; cancellation never stops an existing user task.

Native readable work logs are preferred. Read errors, empty exports and the
30-second export timeout fall back to the recorded conversation. Existing
filtering removes sensitive entries and provider credentials before truncation.

## Queue Compatibility

Real recipient messages queued while a prepared handoff is awaiting its first
successful turn are allowed. Automatic heartbeats, schedules and relay-generated
inputs remain rejected. A known rejection is marked not sent rather than an
ambiguous delivery result.

For attachment queue cards, saving the accompanying prompt collapses its inline
form and displays a saved notice. The existing edit button can reopen editing.
An invalid submission or failed persistence leaves the editable card intact.
The existing PS delivery behavior is unchanged.

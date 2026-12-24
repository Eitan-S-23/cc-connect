# Relay remediation implementation

## Current workflow correction (2026-12-07)

The user's current requirement supersedes the earlier fresh-full-session design:
ordinary card collaboration continues the verified receiver's active model
conversation, context and tool policy. Full tasks use that path; older restricted
presets remain isolated and are refused by the card dispatcher until explicitly
changed. The inbox `/stop` resolves the exact task without clearing its stored
conversation identity. Five-instance acceptance includes Huawei2 by the user's
renewed authorization. Older exclusion statements below are historical only.

Native multiselect management applies one execution-permission change or unbind
to selected outgoing targets. Blocking retains the relationship and requests
task cancellation; it is not proof of process termination. Batch approval never
grants another project's role. Repeated unchanged directions are verified at the
actual source and reused without replacing their original binding identity.

Instance access grants and requests use exact per-App identities. Directory
access exposes local project names without task execution or administrator power.
Instance administrators can manage roles through native forms; the first one
still requires the protected local management bootstrap. All mutations check the
actor, form revision and current role/relationship state before publishing.

This work implements the jointly reviewed 2026-12-06 v3 proposal. Design agreement
does not constitute implementation, native-client acceptance or deployment.

## Delivery contracts

- Bindings are directed relationships with independent source/receiver approval.
  All-to-all selection produces n(n-1) edges, excluding the same project identity.
  A coordinator cannot choose another project's chat or bypass a missing direct
  peer connection. Private topology and routes remain with their owners.
- Restricted execution uses a fresh isolated task session and an adapter capability
  contract. Unsupported backends/old peers reject restricted presets. Normal chat
  modes and existing legacy permissions are preserved explicitly.
- Batches, drafts, approvals and connection generations persist before publication.
  Retries continue unfinished edges; cancellation never silently removes already
  effective relationships. Different approval scopes never merge by union.
- A card navigation must commit the current selection before changing page.
  Callback actors, versions and original delivery routes are verified again.
- Pausing a connection is distinct from confirming a remote task has stopped.
  Unpairing retires trust, stale approvals and related bindings, retaining history.
- Release downloads retry only bounded transient transport failures, restart from
  the trusted origin, strip redirect credentials and verify complete bytes.

## Execution capability

| Receiver | New task presets | Constraints |
| --- | --- | --- |
| Codex, local app-server | Read only, workspace, full | Restricted tasks use a private Codex home and a fresh app-server session. Reject a broader returned sandbox before sending a turn. |
| Codex with project config | Full | Restricted options are unavailable when a project or ancestor supplies `.codex/config.toml`. |
| Codex with a profile, extra arguments or remote app-server | None | The adapter cannot promise the selected boundary. Existing legacy bindings retain their original mode. |
| Claude Code | Full | A fresh adapter/session retains configured tool restrictions and run-as policy. Plan mode is not an OS sandbox. |
| Antigravity (Agy) | Full | A fresh adapter/conversation; no wrapper arguments that could resume another session. Readonly/workspace enforcement is not advertised. |
| Other adapters / older peers | None | New explicit presets fail closed; existing legacy collaboration stays labelled as legacy. |

Read-only and workspace tasks disable network and temporary-directory write
roots. Their input/output operations also require the task's synthetic session
and artifact workspace. A notification inbox never supplies execution authority.
The real Linux Codex sandbox test uses the checksum-pinned official 0.163.0 CLI
without contacting a model. This does not prove Windows sandbox account setup
or a particular installed remote CLI supports the same policy.

## Scope and evidence

The implementation tracks the agreed v3 plan. The following rows identify the
relevant automated coverage and the additional acceptance that needs a real
client or published runtime. Test names identify coverage, not a pass on any
unverified commit.

| Plan | Implemented contract / automated evidence | Separate acceptance |
| --- | --- | --- |
| M01 | Native collaboration, task and instance menus; `TestRelayBindOpensNativeProjectSelection` | Feishu desktop and small-screen navigation |
| M02 | Requestable project visibility, saved selection and deselection scope; catalog tests | Refresh against real remote project changes |
| M03 | Four directions; six edges across three TLS instances; batch recovery tests | Published daemons, mixed same-instance/remote projects |
| M04 | Adapter capability checks, isolated task sessions, actual Linux filesystem denial | Installed target CLIs and Windows runtime sandbox |
| M05 | Verified callback actor, independent owner approvals, original-route fallback | Different Feishu App identities and forwarded cards |
| M06 | Permission, inbox, unsupported boundary and connection errors | Original failing routes after release |
| M07/M08 | Durable saved forms, explicit new drafts, stale callback rejection, concurrent-pair convergence | Unsaved native input and old-card interaction |
| M09 | Pause blocks new work, requests cancellation; unpair invalidates generation | Offline target and reconnect with an active real task |
| M10 | Unicode validation, stable binding keys, renamed targets and form identity regressions | Native rename labels and notifications |
| M11 | Existing-listener reuse; first-use environment-specific fields | Fresh Cloud Studio and first public CA issuance |
| M12 | Durable dispatch, result paging, stop and continue receipts, artifact isolation | Source model continuation and real attachments |
| M13 | Successful-content timestamps, rate-limit/final-frame tests; display/Parent regressions | Native rich-card layout and both streaming paths |
| M14 | Secret-only token input and guidance; bounded trusted-download retry | Real token form and release download on affected route |
| M15 | Versioned journal and generation compatibility; full CI release gate | Baseline comparison after native updates |

Existing A01-A36 obligations remain in [the usability acceptance matrix](relay-usability-acceptance.md).
Historical beta.22 live evidence is a baseline, not evidence for this change.
HTML previews, HTTP fixtures and bridge commands do not establish human Feishu
click or visual acceptance.

## Recovery and bounded work

每批最多新增 11 个项目，实际新申请的方向（有向边）最多 132 个；已勾选的旧绑定原样保留，
不占新增名额。每个会话最多绑定 100 个其他项目。Each poll handles
at most 16 edges within an eight-second budget. Cancellations synchronize at most
four times per connection/retry round; authenticated reconnect, explicit resume
or the owner's retry action starts another bounded round. Exhaustion stays
unconfirmed. Notifications make at most five attempts. Management retains at most
256 local batches and 2048 edges and reports a limit instead of silently deleting
history or accepting unbounded work.

SQLite management state and binding effects are separate durable writes.
The effect stores the intent ID, allowing recovery after the effect succeeds but
the journal checkpoint fails. A restored source binding must restore its pending
receiver confirmation as well. Expiry/cancellation removes the intent's exact
receiver grant even if the target-ready checkpoint was lost; unrelated grants
are preserved. Failed persistence must not publish new consent in memory.
For every receiver, cancellation, expiry and late rejection first ask whether the
source has already committed. A completed source relationship keeps its grant;
an offline source leaves cancellation explicitly unconfirmed. Completion RPCs
must inspect the actual receiver state rather than treating any successful RPC
as a successful binding. A terminal receiver receipt cleans only the matching
source binding. Unpairing a third-party coordinator preserves independent
completed relationships and finishes cleanup of incomplete ones. Terminal edges
cannot be reopened by old callbacks; durable effect recovery precedes backoff.

## Agy conversation continuity

The Agy adapter now consumes native stream-json output and saves the exact
conversation ID from this process before reporting either success or failure.
It no longer guesses a conversation from Gemini-style JSONL directories. Retry
and subsequent human/relay turns pass that ID with --conversation. An upstream
HTTP 500/EOF remains an execution error; delivery or caller wait expiry is not
proof of model failure. The stream keeps one terminal event, rejects mismatched
conversation IDs and does not duplicate the final response after text deltas.

## Verification record

The first native-form repair, commit `56c6b78300e3d12dc9ed37252ecada042b1ae0ef`,
passed focused run `47768686891` and full run `47768686997`, including Windows and
all six build targets. The regression restores the discarded-form dispatcher and
requires the real callback journey to fail before testing the fixed dispatcher.
This was a branch verification, not publication or installation.

The next native UI batch adds Provider edit/batch deletion, Agy tool/usage events,
directory sharing, retained-binding previews and explicit permission selection.
It requires new exact-commit CI and published runtime evidence. Current acceptance
allowlist is local Windows, Tencent container1, Tencent container2 and Huawei1.
Huawei2 is excluded from testing, configuration changes, upgrades and restarts.

The instance selector is first, projects use a multiselect and optional whole-
catalog filtering. Refresh saves selections. Standalone instance changes cannot
capture unsaved form input; the card explains Refresh before changing instances.
Native selector search and mobile appearance still require actual client evidence.
Callback automation must not be reported as proof of client rendering.

Before the recovery fixes, commit `cb312d14e8598ff0d65fb2b29fa238ab97d4d2cd`
passed the [focused relay workflow](https://github.com/Eitan-S-23/cc-connect/actions/runs/47649135285),
including the real Linux Codex sandbox. Its
[full workflow](https://github.com/Eitan-S-23/cc-connect/actions/runs/47649135354)
passed ordinary Linux tests (5125), Windows verification, build/vet and the real
sandbox step, but failed the race suite when a Cron test removed its temporary
directory before the asynchronous run record had finished saving. Subsequent
jobs were skipped. That run does not satisfy the release gate.

The Cron API tests now await `LastRun` under the store lock, after `MarkRun`
finishes its durable write. Recovery changes and these tests require new
exact-commit CI evidence before release. No publication, installation or native
client acceptance is implied by this document.

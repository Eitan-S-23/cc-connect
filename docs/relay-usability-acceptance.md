# Relay usability v3 acceptance

This matrix tracks the 2026-12-05 handoff separately from release publication.
Automated tests use real engines, journals and TLS/WebSocket connections with
controlled agent/platform boundaries. They do not prove a human clicked a Feishu
card or that a public certificate authority accepted a real deployment.

## Handoff matrix

| Case | Implemented behavior / automated evidence | Live acceptance still required |
| --- | --- | --- |
| A01 | Per-target single flight, four-target concurrency, authenticated long poll, replacement cancels old requests | Multiple concurrent pending requests and measured handshake counts |
| A02 | `TestPairingOrdinaryGETDoesNotConsumeHandshakeBudget` | Public endpoint GET and pairing coexistence |
| A03 | Structured HTTP/DNS/TCP/TLS/proxy failures; HTTP classification and secret-redaction tests | Real affected route and proxy contrast |
| A04 | Claim carries its own approval deadline, independent of invitation expiry | Controlled deadline regression and slow user flow |
| A05 | Durable drafts and request-bound approval cards; 30-minute form lifetime | Reopen an old valid card |
| A06 | Terminal requests retained; `TestRelayPairDraftRecoveryAndRepeatedSubmit` | Interrupted confirmation followed by old-button refresh |
| A07 | `TestPairingApproveIsIdempotentAndConflictsAreNotExpired` | Duplicate real callback receipt |
| A08 | Forms and request outcomes persist in the journal | Restart both published daemons during pending approval |
| A09 | Project-specific missing/platform/admin/bind/relay errors | Separate source and destination permission failures |
| A10 | Exact project/platform/user instance administrators; isolation regression | Different Feishu App administrator identities |
| A11 | Five-language buttons, decisions and operation labels | Real-client rendering in supported languages |
| A12 | `TestPairingInviteTrimsOnlyOuterWhitespace`; invitation interception | Secret-input retry through actual Feishu |
| A13 | `TestRelayRemoteInstanceGrantTaskMatrix`: eight task/result combinations over one peer | Published daemons with real agents |
| A14 | Additive grants, revocation and instance deny exceptions tested | Immediate revocation across a live connection |
| A15 | Snapshot/future semantics tested; aliases reject silent remapping | Newly added project and explicit migration |
| A16 | Existing multi-peer transport retains direct-edge routing | Three-instance repeated task round trips |
| A17 | `TestRelayRemoteTwoInstancesLateResultFilesAndReverseTask` | Private-network dialer and public target reverse task |
| A18 | Equal-width single-button rows; card structure tests | Small-screen display and touch targets |
| A19 | Automatic first-use and saved-listener paths; old/new Cloud Studio variables | Unconfigured published daemon |
| A20 | Engine/transport task round trips and durable delivery contracts | Full local-to-Tencent flow, including source model continuation |
| A21 | Automatic address discovery and certificate manager wired to invitation UI | Public CA issuance with normal TLS trust |
| A22 | Missing-input form and preserved drafts; existing certificate-manager failure tests | Occupied port, DNS and validation-route failures |
| A23 | Alias confirmation for both new and saved listeners | Real Tencent repeat invitation and identity stability |
| A24 | `TestPairingSignedAliasAndAdditiveGrants`; identity-bound metadata | Old-format invite and peer-name conflict interaction |
| A25 | Filled defaults, edited draft recovery and canonical scopes | Back/retry flow retaining native multi-select values |
| A26 | Request-bound approval cards and automatic completion | Actual target card approval and source completion |
| A27 | Actor/session checks, durable notification retries and terminal receipts | Delivery interruption and forwarded card |
| A28 | Failed/rejected/cancelled durable terminal states; bounded scheduler | No further ordinary handshake after terminal result |
| A29 | Four cancellation-sync attempts and independent approval deadline | Disconnect/reconnect on both sides |
| A30 | Attempts/failure/deadline budgets, Retry-After and per-target scheduling | Bounded repeated 429/503/outage trace |
| A31 | Idempotent decisions; newer request cancels old; late cancellation preserves approved peer | Concurrent cancel/approve and restart |
| A32 | Alias -> automatic setup -> defaults -> direct approval code path | Complete normal UI on both server and Cloud Studio |
| A33 | No pre-written URL required for recognized Cloud Studio daemon environment | Fresh isolated instance, compared with existing Tencent 2 configuration |
| A34 | Current/legacy environment tests; invalid metadata retains proxy setup | Actual daemon environment versus login shell |
| A35 | `TestRelayPeerEndpointFormsOnlyShowRelevantFields` | Native card fields on each real mode |
| A36 | Listener/alias/node identity persistence; upgrade-compatible exact scopes | Saved-config restart and independent container repeat |

## Additional requested features

- Display: `TestCUJ_D2_DisplaySwitchAndRestore`, exact actor checks, failed-save
  rollback, restart/reset/isolation, final event to rich card, fixed completion
  time across refresh and midnight. Native Feishu callback and live persistence
  remain part of deployment acceptance.
- Directory: the Parent regression failed with the previous browse-only behavior;
  new Parent mutates the work directory, resets the old session, preserves history
  and refreshes the listing. Pagination remains read-only.
- Upgrade: protected persistent credentials, token validation, cross-project CAS,
  trusted API scope, redirect stripping, malformed config failure, anonymous/token
  HTTP errors and native secret-form tests. A synthetic token is not evidence of
  a user's valid GitHub token, and no real token is written to this report.

## Execution record

Local Windows focused display/directory/updater/Relay suites passed. The two-instance
2x2 task matrix and reverse task/result paths passed. Full Windows tests exposed
a pre-existing media-test teardown race; its queued-turn completion wait is now
explicit. The full serial Windows suite then passed, as did build/vet and the
new feature race cases. Large-result restart recovery passed on an isolated
race retry. The existing slow bulk-file race deadline failed on both this branch
and unchanged main on the same Windows host; no timeout or assertion was relaxed.
Full Linux race/default CI and Windows Actions remain required before publication.
Failed local runs are retained as evidence rather than overwritten.

Before release, all four remote identities and installed versions were checked:
Tencent 1/2 and Huawei 2 had beta.19; Huawei 1 had beta.17. Authenticated bridge
commands reached the native updater. Tencent anonymous GitHub requests returned
HTTP 403 with exhausted rate-limit headers. Huawei already recognized the correct
fork repository. These are pre-release checks, not deployment acceptance.

Huawei Nginx already occupies ports 80/443. Public CA validation requires an
appropriate route and must not replace that service. No public CA success or
fresh Cloud Studio full UI success has been recorded at this stage.

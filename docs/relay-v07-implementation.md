# Relay v0.7 implementation record

Baseline: Eitan-S-23/cc-connect `d4ca301b70f7eb40228ead9fa81c4c2d30c64750`.
Development archive branch: `feat/relay-v07`; publication branch: `release/relay-v07`.
Workspace: `/workspace/codex10/cc-connect`.
The original review checkout and running service are preserved.

## Scope and source evidence

The frozen design, walkthrough, two Claude reviews and raw responses were read;
all five hashes in the provided delivery manifest matched. At initial verification
and the later complete fetch, fork `main` remained d4ca301. The running binary
matched `v1.5.1-beta.17+provider-form.1`, SHA256
`a432562ddce8dd16681d9580922169343ecf61ec7c2f84fc722b2ecb4dbb2f70`.
This is a separate development checkout, not a deployed replacement.

A → B → C are in scope; D forwarding is not. Development and isolated tests are
authorized. Releases, deployments, service restarts, real ports/permissions and
production certificate issuance require separate authorization.

## Implementation map

| Stage | Code | Behavioral coverage | Documentation | Implementation |
| --- | --- | --- | --- | --- |
| A | `internal/relaytask`, `core/relay_tasks*`, fixed turn in engine/retry, local task API/CLI | timeout/late notice, source busy, failed chat, restart/crash boundaries, fixed turn/old stop/force unlock/retry, NO_REPLY, pruning/replay/HWM | `relay-tasks.md`, walkthrough | Implemented |
| B | `internal/relaypeer`, `internal/relayfiles`, `core/relay_remote*`, peer forms/API/CLI, Feishu callbacks | two OS processes, bidirectional WSS/tasks/files, large result recovery, three direct nodes/no transit, identity/ACL/inbox, form actor/session, upload with human turn, immutable exports/read shares, links/FIFO/mounts | `relay-peers.md`, `relay-acceptance.md` | Implemented; external acceptance pending |
| C | `internal/relaycert`, listener lifecycle, explicit CLI configuration/discovery | actual ACME protocol against local mock CA: IP/profile/HTTP-01/account reuse; renewal/failure/restart/hot TLS/expiry/conflicting port | `relay-certificates.md`, `relay-acceptance.md` | Implemented; production acceptance pending, automatic chat button hidden |

## Deliberate implementation choices

- A cancelled relay retires the adapter process. Untagged event streams cannot
  prove which cancelled turn produced an event; normal session resume policy
  supplies the next context. No invented model continuation after chat delivery.
- `source_received`, text delivery, per-file delivery and explicit model ack are
  separate. Platform acceptance is not proof the human read the notice; model
  ack is not proof that later work finished. Ambiguous platform receipts can duplicate.
- B uses direct signed Ed25519 WSS, short-lived HMAC invite proofs, native private
  forms or protected local JSON CLI. No central relay, implicit transit or public
  management socket. Files have a separate quota and low-priority transport slots.
- Active source submitters and recovery share the same per-target lock; recovery
  cannot fence a task that the current sender is still placing on the wire.
- Bulk result/file transfers use their own five-minute deadline and cancel on
  manager shutdown. Short control requests retain their independent budget.
- Durable terminal reads use a bounded 32 MiB/64-entry cache, invalidated before
  journal transactions and checked for expiry on every read. Large result text
  is not repeatedly decoded for each file chunk; mutable fields are copied.
- Input copies are verified inside the target workdir before admission; share
  reads use an immutable snapshot for all chunks. Hashing is outside the model
  reservation and shared admission lock. Private routes never cross the wire.
- Results exceeding a frame are chunked and digest-checked before acknowledgement;
  journal text quota is 16 MiB with explicit interrupted/truncated state above it.
- Linux strict access combines os.Root and statx mount/link checks; Windows uses
  pinned directory-relative NtCreateFile with OBJ_DONT_REPARSE. Other OS file
  sharing fails closed. Windows runtime/ACL/crash acceptance is not claimed.
- C pins acmez/v3 v3.1.2, supports IP `shortlived` via HTTP-01, checks advertised
  profiles, saves account keys before registration and atomically replaces a
  combined cert/key bundle. Renewal uses actual validity, not a fixed lifetime.
- Candidate discovery does not prove inbound reachability. Automatic HTTPS is
  available for explicit CLI acceptance, hidden from chat pending real acceptance.

## Local verification evidence

Logs are in `/workspace/codex10/.local-state/`; final check outcomes are recorded
in [the verification report](relay-v07-verification.md). Baseline and pre-fix failure evidence:

- `relay-baseline-tests.log`: original relay tests.
- `relay-regression-before.log`: original source loses late result/target delivery failure result.
- `relay-b-attachment-before.log`: attachment failure suppressed text notification.
- `relay-review-before.log`: local special-name exports, explicit source aliases, invitation attachments, ignored local inputs and handshake cancellation regressions.
- `relay-active-submit-before.log`: recovery incorrectly fenced a live source submission.
- `relay-slow-transfer-before.log`: a large result repeatedly hit the control request deadline.
- `relay-terminal-cache-before.log`: combined race/coverage instrumentation exposed repeated large-record decoding during artifact transfer; bounded durable-read caching removes that contention.
- `relay-additional-tests.log`: fixed-turn/retry, expiry, snapshot and two-process recovery pass under race.
- `relay-c-tests.log`: isolated ACME lifecycle pass (no production issuance).
- Web assets built with the repository's frozen pnpm lock.
- Full `go build ./...` and ordinary `go test ./...` passed during development.
- Final lint/race/CUJ/smoke/regression and Windows build results: see the verification report.

The initial review checkout contained a disconnected historical parent even
though Git did not mark it shallow. A complete `fetch --refetch` restored objects;
`git fsck --connectivity-only` and the prescribed lint baseline ancestry then passed.
No branch was rebased or reset and no remote source was changed.

## Pending external acceptance

- [ ] Actual Cloud Studio port publication and cookie-free external WSS, idle/
  maximum connection lifetime, proxy limits, sleep/restart/address changes.
- [ ] Actual platform native forms and file attachment delivery/limits.
- [ ] Real Windows NTFS reparse/junction/mount/concurrent-replacement/ACL and
  file/certificate crash durability. Cross-compilation is not runtime evidence.
- [ ] Real long-lived agent workdir access, permissions, cancellation and resume.
- [ ] Authorized ordinary-cloud TCP 80 and business endpoint, public IP CA profile,
  real short-lived certificate, renewal/hot reload/failure and expiry handling.
- [ ] Remote CI, tagged release and built-in updater installation: local validation is not an Actions Release.
  After development delivery, the user authorized branch/PR publication and a Release, but not installation.
  The publication branch reuses the existing full CI and Linux/Windows release checks; the development-only
  dedicated workflow is omitted because the existing OAuth login lacks permission to add workflows.
  Feature source/tests are identical. Current remote evidence belongs to the PR, Actions and Release.

Concrete preparation, acceptance steps and required authorization are in
`relay-acceptance.md`. No external item above is being represented as passed.

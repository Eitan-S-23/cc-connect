# Relay usability and upgrade authentication

Baseline: main `22f951e85d3090626fac3b821b89ab2ac5bd4872` (2026-12-05).
Requirements: handoff v3, R1-R13 and A01-A36, selectable GitHub update authentication,
parent-directory switching, and `/display` with rich-card completion timestamps.

## Implementation sequence

1. Authenticated updater: explicit anonymous/token mode, protected credential persistence,
   native administrator form, shared check/install policy, trusted API asset downloads,
   redirect credential isolation, classified failures and regression tests.
2. Pairing reliability: durable request outcomes, idempotent decisions/completion,
   bounded per-target retries, cancellation and recovery, detailed transport errors.
3. Pairing interaction: verified instance aliases, operation presets, request-bound
   translated approval cards, recoverable forms, truthful progress and notifications.
4. Instance authorization: explicit administration, project and instance grants,
   additive editing/revocation, project discovery and bidirectional binding.
5. Endpoint setup: platform discovery, saved configuration reuse, ordinary-server
   automatic certificate setup, conditional fields and genuine first-use validation.

## Validation and release

- Add regression coverage before production fixes where feasible; assert failures
  on the baseline and success on the implementation. Add user-facing CUJs for
  multi-step flows and card callback/identity tests.
- Run focused tests, full suite, CUJs, build/vet, race and required Actions checks.
- Preserve all existing services and state. Merge main only after required checks;
  create an exact-source release tag, require successful Actions publication and
  verify assets/checksums before any updater installation.
- Use the existing robot updater once per independent process on Tencent 1/2 and
  Huawei 1/2. Record installed version, process readiness and unchanged unrelated state.
- Exercise real invitation, approval, connection, binding, task execution and result
  delivery, including reverse tasks, multi-project scope and failure/recovery paths.
- Keep first-use, existing-configuration, API simulation and real messaging UI
  evidence separate. Never mark a blocked or unexecuted acceptance case passed.

## Evidence status

The full Windows suite (`goolm,no_web`, serial packages), build and vet passed.
Focused updater, pairing, display, directory, config, command and Feishu suites
also passed. The parent-directory regression failed on the prior behavior and
passed after the mutation fix. Both directions of a 2x2 project matrix executed
tasks and recovered their corresponding results over one paired connection.

Windows race checks passed the new feature cases without a race report. The
large-result recovery test passed on isolated retry. The existing slow bulk-file
race test exceeded its deadline on both this branch and unchanged main on the
same Windows host; it was not skipped or weakened. Required Linux full race and
Windows Actions checks remain the publication gate. Publication and live
interaction are still pending.

All four SSH identities were verified on 2026-12-05 using existing host trust.
Tencent 1/2 and Huawei 2 run beta.19, Huawei 1 runs beta.17. No deployment has
occurred. Both Tencent instances have 11 projects; Huawei instances have 22.
All four have authenticated bridge and management endpoints enabled. Existing
Nginx occupies 80/443 on Huawei; automatic CA setup cannot take those ports.
Live first-use and real user button clicks are not proven by test callbacks.

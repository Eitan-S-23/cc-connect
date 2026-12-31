# Backend Code-Specs

Read the repository's `AGENTS.md` before implementation. These specifications
describe contracts, not permission to build, install, restart or write elsewhere.

## Pre-Development Checklist

- [Queue creation and access notices](queue-access.md): draft-only native task
  creation, atomic admission and explicitly selected approval notification projects.

- [Context maintenance](context-maintenance.md): native receipts, exact-ID
  compaction, confirmed history cleanup and persistent context-exhaustion pauses.

- [Reply display](display-mode.md): project-scoped mode selection and fixed rich
  completion timestamps.
- [Provider quota and retry cleanup](provider-quota-retry.md): independent
  quota queries, default-off card settings and scoped native failure cleanup.

- [Live delegation](relay-live.md): global switch, private inbox routing,
  atomic idle admission and normal conversation output.
- [Managed bridge skills](managed-skills.md): native installation, embedded
  guidance and chat-scoped queue receipts for delegated follow-ups.
- [Managed collaboration](relay-management.md): directed approval batches,
  recovery checkpoints, task isolation and native form navigation.
- [File review](relay-file-review.md): scoped discovery, stdout/range reads,
  immutable review handles and recipient-only task/input retrieval.
- [Provider management](provider-management.md): native edit/delete forms,
  configuration revisions, secret handling and affected-session isolation.
- [Project creation](project-creation.md): same-agent templates, sequential bot
  authorization, durable recovery and activation checks.

- [Release-first updates](release-first.md): tagged Actions artifacts, full-suite
  gates, unpublished-version ordering and updater-only deployment.
- [Windows restart and upgrade](windows-restart-upgrade.md): independent task
  coordination, unique backups, activation verification and real process tests.
- [Agent preferences](agent-preferences.md): durable mode/reasoning selections,
  workspace isolation, startup restoration and failure rollback.
- [Antigravity adapter](agy-contracts.md): provider catalog, per-model effort,
  selected model arguments, and one terminal event per turn.

- [Directory-list callbacks](dir-list-callbacks.md): actor identity, bound paths,
  failure atomicity and the existing directory-switch mutation boundary.
- [Container regression](container-regression.md): Windows-to-Linux artifacts,
  embedded shell bytes, isolated output paths and verification levels.
- Read the [test contracts](../unit-test/dir-list.md) when changing either flow.

## Quality Check

Run focused directory and CUJ tests, the full affected packages, `go vet` and
compilation. Distinguish a package pass from a full repository suite pass.

Only spec files exist here. No Trellis task scripts or workflow have been
installed, and task creation or archival must not be invented from these files.

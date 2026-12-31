# Windows managed restart and upgrade

- Native worker CLI/API clients may inherit supervisor environment variables.
  Apply the start gate and supervised elevation requirement only to actual
  daemon startup, not version/skills/relay commands. Daemon, controller and task
  management retain their own elevation checks; API authorization is unchanged.

- `/restart` and the post-install restart use the same host lifecycle.
- Bind one task/action to the current config through the live process ancestry;
  verify process creation times and task fingerprint before destructive actions.
- An independent scheduled-task controller must survive old Job Object cleanup.
  Never implement stop-and-start in the business process that is being stopped.
- Acknowledgment precedes shutdown. A committed shutdown precedes task stop.
  Actual old process exit and task state precede replacement startup.
- The plan binds the original instance; `RegisteredTask.Run` returns a separate
  replacement instance ID. Rollback may stop only that replacement, never the
  original ID or an instance inferred from a later enumeration. If the task is
  already stopped, rollback still waits for the identified process handles to
  exit. Reject changed definitions, multiple instances and unknown running IDs.
- Download/checksum verification precedes downtime. Windows backups have unique
  transaction ownership; pending installations reject duplicates.
- Separate installed bytes, healthy running main/supervisor, and delivered
  notifications. A legacy supervisor or failed activation cannot report success.
- Occupied known histories may remain; permission errors must not be silently
  swallowed. Only checksum-matching owned files can be pruned. Keep rollback
  copies and a bounded history; fail explicitly if occupancy exhausts it.
- Windows process tests must run on Windows, including scheduled-task/Python
  launcher fixtures. Cross-compilation and RestartCh mocks are insufficient.
  For occupied legacy-backup tests, launch the real helper from the `.old`
  filename and prove it cannot be removed before exercising the updater. Avoid
  a setup-only rename of a freshly launched executable: Windows can temporarily
  deny that rename before the actual regression assertion is reached. Run the
  same fixture on pre-fix source and require the specific upgrade failure.
  Cover both a replacement that exits before readiness and one that stays alive
  to report an activation failure. Migration fixtures must bind to the real task
  and live process ancestry before stopping it.
- Preserve Unix/standalone behavior and release-first deployment gates.
- Upgrade/restart requests record the initiating project as well as its exact
  platform/chat. Startup uses `QueueRestartNotification`, leaving a durable
  receipt instead of consuming it before delivery. Legacy requests require one
  matching saved route; ambiguous or missing routes never broadcast to all Apps.
  Wait for that project's platform readiness, persist bounded attempts, and use
  a stable delivery ID on durable platforms. Preserve unconfirmed failures for
  diagnostics; a completed receipt never replays on the next boot. Notification
  failure never prevents activation or rollback startup.
- Durable notification tests observe the receipt under `restartDeliveryMu`, the
  same lock used by journal writers. A platform Send receipt is not proof that
  the following atomic receipt rewrite has finished. Keep read failures fatal
  and verify that an observer waits while the journal writer holds the lock.
- See `docs/windows-restart-upgrade.md` for bootstrap maintenance and limitations.

## Scenario: The old Windows supervisor hands off a restart

### 1. Scope / Trigger

Both same-version and upgrade restarts. Stopping the scheduled-task launcher
does not always terminate the supervisor it launched.

### 2. Signatures

- `waitForCommittedRestart(SupervisorConfig) (retire bool, err error)`.
- `stopBoundTask(task restartTask, handles []windows.Handle, deadline time.Time) error`.

### 3. Contracts

- After its child and the child's Job Object have been cleaned up, the old
  supervisor retires on a matching shutdown commit and supervisor identity.
  It does not wait for the controller result or spawn another child.
- The controller verifies the bound definition and stops only the original
  running instance. The launcher may already have stopped; either way, the
  controller must observe the task stopped and both old process handles exited
  before starting the original task. No new marker or timeout is needed.

### 4. Validation & Error Matrix

| Condition | Required result |
| --- | --- |
| Missing or mismatched shutdown commit | Do not retire for this handoff |
| Original task stopped but old supervisor still present | Wait; on timeout, do not start |
| Changed definition or a different running instance | Refuse to stop or replace it |
| Original task stopped and both identified processes exited | Start the original task and verify the new identities |

### 5. Good / Base / Bad Cases

- Base: an ordinary restart changes process identities, not the running image.
- Good: a launcher that ends with its supervisor is accepted without a second stop.
- Bad: treating the scheduler state alone as proof that the old supervisor exited.

### 6. Tests Required

Run `TestWindowsSupervisorRetiresAfterCommittedRestart`, the stopped-task tests,
and `TestWindowsTaskRestartContinuousUpgrades` with both launchers on an isolated
Windows task runner. Keep local mock/process checks distinct from the task run.

### 7. Wrong vs Correct

Wrong: the supervisor waits for a controller result that requires its own exit.
Correct: the matching supervisor exits on commit; the controller proves exit.

## Scenario: Interrupted managed upgrade

### 1. Scope / Trigger

The updater installed a verified Windows image, but the old task did not stop
or the replacement never became ready. This is distinct from ordinary restart.

### 2. Signatures

- `ConfirmRestartReady(config, version, digest string) error`.
- `rollbackRestart(plan restartPlan, replacementGUID string) string`.

### 3. Contracts

- An update-owned controller uses the existing receipt backup. It uses the
  shared supervisor handoff above and keeps its separate bounded stop deadline.
- Reconcile a failed upgrade on a later healthy boot only when the same task
  definition has a new instance GUID, both current processes and executable
  match the plan and receipt, and all former identified processes exited.
  Preserve the failed controller result; do not add a new receipt state.
- Rollback verifies and restores the backup, then starts the original task.
  Report failed notification handling, but do not let it block task startup.
  When the running image does not match the planned version and digest, keep
  the controller's rollback result rather than treating that boot as recovery.

### 4. Validation & Error Matrix

| Condition | Required result |
| --- | --- |
| Original task has retired and its old processes exited | Start verified replacement |
| Unknown running instance or changed definition | Stop without touching that task |
| Replacement not ready | Verify and stop only the replacement, restore the backup |
| Malformed rollback notification | Report diagnostic, continue starting prior task |
| Restored prior version starts | Report the original failure and rollback result |
| Later boot matches failed plan and receipt | Mark existing receipt healthy |
| Older released updater still sees unresolved state | Separate maintenance verification, no manual bypass |

### 5. Good / Base / Bad Cases

- Base: A -> B, both old processes exit, and readiness activates B.
- Good: a later boot verifies F after interruption without discarding the failure record.
- Bad: report success because the new image is present, or block rollback on a message file.

### 6. Tests Required

Run `TestWindowsUpgradeRollbackStartsPreviousEvenIfNotificationFails`,
`TestWindowsUpgradeRollbackKeepsRestoredBinaryResult`, and the opt-in
`TestWindowsTaskRestartContinuousUpgrades` on an isolated Windows runner.
The latter exercises actual task instances, two launchers and later boot
reconciliation. A unit mock is not a task-level pass.

### 7. Wrong vs Correct

Wrong: wait for the controller result in the old update supervisor after its
main exits. Correct: retire after the matching commit, and let the controller
verify that the original task and both identified process handles have exited.

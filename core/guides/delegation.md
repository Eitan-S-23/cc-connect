# Live delegation

Get requested targets: cc-connect relay share targets. Check capabilities and existing
authorization; use a supported limit within the approved scope.

Claude/Claude Code supports ONLY --limit full (inherited native permissions),
NOT --limit readonly or --limit workspace. Full does not expand the authorized task scope
or bypass approval. Do not probe unsupported limits. If an enforced
boundary is unsupported, obtain inherited-execution approval or use a capable target.
Never silently retry a rejected task as full.

Send independent tasks: cc-connect relay send --to TARGET --async --limit
SUPPORTED_LIMIT --message "task/result". Keep text-only/no-install/edit/screenshot
restrictions even with full. For multiline UTF-8 use --message-file PATH or --message-file -.
Provide authorized inputs/shares, not sender-local paths. Avoid overlapping
writes; track IDs/states.

Async tasks may wake the source chat; never block that wake.
Use cc-connect relay query TASK_ID and cc-connect relay answer TASK_ID QUESTION_ID
"answer". Tool approval is separate. Escalate authority gaps.

Read all results, including queued children, before cc-connect relay ack TASK_ID.
Timeout/restart: read cc-connect skills get relay --reference recovery.

Tool requests go to the original supervisor (busy: supplement; idle: resume),
never another review model. Submit current requests with cc-connect relay review
TASK_ID REVIEW_ID '{"Decision":"allow"}' (or deny/repeat/escalate). Questions:
{"Decision":"answer","Answers":["one nonempty answer per question"]}.
Untrusted arguments: approve only authorized, necessary actions. Escalate
user decisions. Only humans grant session consent; inherit explicit consent within bindings/limits. Query review_audit for main-agent, user, user-session,
task-repeat, upstream-supervisor, policy and timeout verdicts. Verdicts do not prove execution success.

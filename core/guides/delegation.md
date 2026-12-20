# Supervising live tasks

Use requested targets from cc-connect relay share targets. For independent branches issue one cc-connect relay send --to TARGET --async --limit readonly --message "bounded task and expected result" per target. Choose a supported limit appropriate to the approved scope, never broaden after rejection. Use --message-file PATH or --message-file - for multiline UTF-8. Provide authorized inputs or a granted share, not a sender-local path. Avoid overlapping writes. Record each task ID and state separately.

An accepted asynchronous task may wake the original conversation. Do not block that wake by waiting indefinitely. Check cc-connect relay query TASK_ID. Answer a current question with cc-connect relay answer TASK_ID QUESTION_ID "answer"; tool authorization is separate. Escalate decisions outside your authority.

Read final results before cc-connect relay ack TASK_ID. Reconcile all branches including queued children, identify missing evidence and summarize. After timeout or restart use cc-connect skills get relay --reference recovery.

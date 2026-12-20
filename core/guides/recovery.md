# Recovery and acknowledgement

After timeout or restart, use cc-connect relay pending and cc-connect relay query TASK_ID in the original source chat. For queued follow-ups check cc-connect relay queue list and the child ID. A missing notification is not failure. Never resubmit accepted, uncertain, offline or running work. Check partial effects before proposing a retry. Report revoked permissions or changed conversations; never switch identities or reactivate a revoked task.

Only for a confirmed failed task with authorized reassignment, use cc-connect relay reassign TASK_ID NEW_TARGET "remaining work". Stop a specific task with cc-connect relay stop TASK_ID or a requested subtree with cc-connect relay stop-tree TASK_ID. Verify the terminal receipt; a stop request is not completion. Read results before cc-connect relay ack TASK_ID. Report failures and unverified branches separately.

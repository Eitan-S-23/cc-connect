# Follow-ups on a running delegated task

- Live input: cc-connect relay steer TASK_ID "supplement". A question needs relay answer instead. If unsupported, offer the queue; queue only when requested. Never queue an uncertain steer automatically.
- Separate follow-up after success: cc-connect relay queue add TASK_ID REQUEST_ID "text". Choose a unique non-secret request ID per action (1-64 letters, digits, hyphens or underscores). Keep the same ID and text on retry. Save the returned queue ID. Use a separate call and receipt per task.
- Inspect cc-connect relay queue list. Use cc-connect relay queue pause ID, resume ID, first ID or remove ID with a queue ID. First changes order, not pause state. Removal does not stop a running task. Confirm scope before destructive actions. /relay queue remains available in chat.
- Offline or busy workers can delay dispatch. Failed parents block items. For submitted work query the child task ID. Do not resubmit uncertain items without reconciling receipts.

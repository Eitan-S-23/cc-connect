# CC Connect in this chat

Only use a bridge action when requested. Preserve the injected project, session and data directory. If PATH differs use the executable in CC_CONNECT_BIN instead of cc-connect. Never print session keys, credentials or complete configuration. If the command or chat environment is unavailable, explain the limitation; do not guess a chat.

- Ordinary replies are delivered automatically. For an extra message use cc-connect send "message". For a reviewed artifact use cc-connect send --file "absolute path" or --image "absolute path". Check the receipt. Do not send unrelated content or duplicate uncertain sends.
- One-time reminder: cc-connect timer add 10m "reminder". Recurring: cc-connect cron add --cron "0 9 * * *" --prompt "task". Verify timing, timezone and scope. Check timer list or cron list before retrying. Use --help for supported edits. Do not substitute shell jobs for prompts.
- For collaboration read cc-connect skills get relay. For conversation status use the chat's /status. Session switching and /new are user controls, not permission to discard context. Never change a binding, permissions, provider or session just to deliver a message.

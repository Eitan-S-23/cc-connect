# CC Connect in this chat

Only use a bridge action when requested. Preserve the injected project, session and data directory. If PATH differs use the executable in CC_CONNECT_BIN instead of cc-connect. Never print session keys, credentials or complete configuration. If the command or chat environment is unavailable, explain the limitation; do not guess a chat.

- Ordinary replies are delivered automatically. For an extra message use cc-connect send "message". For a reviewed artifact use cc-connect send --file "absolute path" or --image "absolute path". Check the receipt. Do not send unrelated content or duplicate uncertain sends.
- One-time reminder: cc-connect timer add 10m "reminder". Recurring: cc-connect cron add --cron "0 9 * * *" --prompt "task". Verify timing, timezone and scope. Check timer list or cron list before retrying. Use --help for supported edits. Do not substitute shell jobs for prompts.
- For collaboration read cc-connect skills get relay. For conversation status use the chat's /status. Session switching and /new are user controls, not permission to discard context. Never change a binding, permissions, provider or session just to deliver a message.
- /usage queries native usage and the selected provider's verified quota independently. /usage quota opens per-bot footer/refresh settings, both OFF by default; refresh intervals are 30-3600 seconds (default 60), manual refresh has a 10-second cooldown. Missing usage or money units are unknown, not zero or assumed dollars. Keys never belong in prompts, cards or logs.
- /queue settings or /autoretry cleanup opens default-OFF cleanup after success for Claude Code and Codex. Only exact, automatically replayed pure-failure chains can be cleaned after a confirmed native success and safe original-thread teardown, with backups. Original requests, manual supplements, useful/tool content and chat/thread identities stay intact. Unconfirmed history stays intact; periodic successful repetitions are not errors. The queue maximum 999 is total executions, not retries until success.
- /handoff sends consent invitations to selected targets. Acceptance produces a persistent message in the recipient's original chat and a source receipt; it prepares a new local conversation without automatically sending work. The first real input carries the snapshot once, confirmed against native input history rather than model success. Uncertain delivery pauses queued work and never silently switches the thread.

Retry cleanup uses exact live CC Connect terminal failures together with native
input checkpoints. It never guesses a request from unrelated 429 log lines.
Request IDs, failure markers and creation provenance are internal metadata, not
extra model prompt text. An unrelated empty rollout does not imply shared history;
real native references and unverifiable nonempty histories still prevent repair.
Automatic cleanup checks a 512 MiB backup budget and never deletes old backups to
make room. Upgrading does not retroactively identify untracked historical retries.

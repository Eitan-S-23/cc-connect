# Provider Quota And Cleanup After Success

## Commands

`/usage` queries native agent usage and selected-provider quota independently.
`/usage refresh` refreshes quota only. `/usage quota` opens the interactive
settings card, with display, auto-refresh and custom interval controls, presets,
Save, Cancel and Refresh. Long controls occupy a separate row.

Footer display and auto-refresh are both OFF by default. Default refresh is
60 seconds; allowed range is 30-3600 seconds. Auto-refresh is active-work only,
not an idle background polling service. Manual refresh has a 10-second cooldown.
The process shares bounded single-flight caches keyed by provider endpoint,
credential, API type and unit/scale, not merely provider name.

Unknown used/remaining values are not zero. The API's key limit, unlimited key
quota and an account balance are separate concepts. A failed refresh retains
the last successful number, marked stale with its timestamp. No API key enters
model input, cards, logs or stored settings.

## Initial Interfaces

Both interfaces use GET with `Authorization: Bearer <configured key>`.

| API | Endpoint | Initially verified site routes |
| --- | --- | --- |
| Sub2API | `/v1/usage` | `www.mirtop.online`, `api.xingchiapi.com`, `ai.chatflowsai.com`, `gogo.aiqingxiang.xyz`, `sub.omniai.cc`, `apikey.casa` |
| New API | `/api/usage/token/` | `ai.venlacy.com`, `api.lwgm.me`, `windhub.cc`, `freegg.app` |

Verification used one representative configured key per site, not every alias
or account. Provider changes, permissions and deployment differences may cause
queries to fail. Unconfirmed sites (including unverified AnyRouter real balance)
are not silently treated as supported. Redirects and public unencrypted HTTP
are rejected; explicit private/loopback HTTP is allowed for local deployments.

Per-provider Env overrides can opt a known deployment into an interface:

```toml
[projects.agent.providers.env]
CC_QUOTA_API = "newapi" # or "sub2api"
CC_QUOTA_UNIT = "USD"  # optional, only when the deployment documents this unit
CC_QUOTA_SCALE = "500000" # optional, documented units per displayed unit
```

The example scale is not a universal New API rule. Without explicit conversion
or public `/api/status` metadata that specifies a recognized currency and
`quota_per_unit`, New API values remain raw quota units. Account balance is
shown only when explicitly returned by the authenticated site. Sub2API used
amounts can remain unknown.

## Retry Cleanup

`/queue settings` opens the cleanup card. `/queue cleanup on|off` and
`/autoretry cleanup on|off` change the same per-bot setting. It defaults OFF
and is independent of quota display and automatic rate-limit retry.

Initial support includes both Claude Code and Codex. Only an exact automatically
replayed retry chain with native history-prefix checkpoints and a corroborated
terminal success can be cleaned. Original requests, manual supplements,
partially useful outputs, tools and links, unknown records and the original
thread/chat are retained. A successful periodic/repeated execution is not noise.
Maximum queue count 999 remains total executions, not retries until success.

Cleanup runs at a safe boundary before the next queued turn. Only the matching
native runtime closes; it must settle before history is edited. A unique backup
is made first. Codex performs rooted atomic JSONL replacement and a scoped
SQLite projection transaction; Claude preserves `uuid`, `parentUuid`,
`sessionId` and tool links in its own selected native store. Unknown, shared,
unsettled or linked history is refused. Failed replacements roll back and retain
the backup. Record padding keeps byte offsets/file size unchanged while reducing
model-visible context text.

The exact same native thread is resumed in the original chat without an automatic
work prompt. Remaining executions and explicit pauses are preserved. Unsafe
close/resume pauses queued work instead of silently creating a new thread.

This is not a global cleanup of all earlier errors. Unsupported or uncorroborated
formats are retained, and manually entered error descriptions are never removed.

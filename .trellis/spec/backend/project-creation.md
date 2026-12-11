# Project Creation

## Scope and Interfaces

`/project new` uses `ProjectCreationCallbacks.Options/Preview/Apply`,
`ProjectRegistrar.Begin/Poll`, and the `project_creation` durable journal.
Only an instance administrator in a verified private chat may create projects.
The fixed batch page uses a per-owner, per-batch expiring capability. The token
is in the URL fragment and POST body; it is not sent as an ordinary GET query.

## Contracts

Agent choices come from the current binary's registry. Template choices are
local projects of exactly that agent type; the backend independently checks
the type and template revision at preview, confirmation and save. Provider
references are expanded to project-local copies. Preserve Provider selection,
model and applicable settings; do not copy App identity, users, sessions or
bindings. Disable new heartbeat schedules. Give every runtime an independent
home/cache/workspace. Validate every runtime descendant before creating paths,
including existing links and broken links. Reasonix requires a distinct service
endpoint; tmux uses a separate auto-created session.

Adapters must use the project's configured runtime home for authentication
profiles, permission overlays and session discovery. Provider/model copying
must remain sufficient for API-key based operation when supported; personal
OAuth state is never copied from the template.

Preview contains the exact names, count and editable per-item settings. Nothing
is registered before confirmation. Each App has a fresh device authorization;
only after approval is durably saved may the next item begin. Persist encrypted
registration and approved credentials under the instance identity. Commit the
operation ID in the same config append so recovery after a journal failure can
recognize its exact effect. Original config bytes and projects are preserved.

Network calls honor cancellation and run outside the card-state lock. Reload
the durable batch after each call. Cancellation stops new authorizations but
checks an already-open authorization to completion/expiry; an approved App's
credentials are saved even if the rest of the batch is cancelled. A failed save
retains encrypted credentials for explicit retry. Repeated confirmation cannot
start the same item again. Revoked administrators cannot advance a batch.

The fixed batch page shows only item names/state/current official authorization
URL. It never discloses App secrets or device codes. User-initiated opening may
reuse a named authorization window for subsequent URLs; popup restrictions must
leave an explicit next-link button. Do not promise automatic redirection inside
the official authorization page. A loopback fallback is desktop-local only.

Saving configuration is distinct from activation and model readiness. Restart
is explicit, checks active work, and follows the existing native restart path.
Only the newly configured robot platform's readiness counts; an unrelated
bridge connection cannot mark it ready. This feature does not hot-add engines.

## Validation Matrix

| Event | Outcome |
| --- | --- |
| Cross-type or changed template | Reject before registration/save |
| Duplicate names/App IDs or redirected runtime child | Reject, preserve config |
| Repeated confirm | One sequence of independent authorizations |
| Cancel during poll | Responsive callback; preserve any approved credentials |
| Config saved but journal checkpoint missing | Replay recognizes operation ID |
| Wrong/expired token or revoked owner | No batch data disclosed |
| Existing work during activation | Saved state retained, restart rejected |

## Tests and Acceptance

Run `TestProjectCreation*` with race detection in CI, including real Feishu card
serialization -> callback -> Engine -> temporary config. The HTTP service and
registration endpoint are external fixtures in automated tests. A live official
authorization still requires the account owner's browser approval. Actual
mobile rendering, official-page name prefill, activation and model response
are separate acceptance evidence; never infer them from callbacks alone.

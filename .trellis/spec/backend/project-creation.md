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

For `antigravity`, `ApplyProjectCreation` prepares
`projectCreationAgySettings(project, runtimeRoot)` before creating runtime paths.
When the selected Provider or project environment supplies a nonempty effective
`GEMINI_API_KEY`, save `home/.gemini/antigravity-cli/settings.json` with
`"modelProvider": "gemini"` before appending the project config. Match turn
precedence: project env, then the selected Provider's nonempty `api_key`, then
its `env.GEMINI_API_KEY` (including an explicit empty override). An inactive
Provider's key must not select authentication. Preserve the URL, key and model;
the settings file contains no copied personal OAuth credentials or API key.

Merge only a missing/empty `modelProvider`, preserving unrelated JSON values and
an existing explicit authentication choice. Validate directory descendants and
the settings file before any mkdir; redirected paths, nonregular settings and
malformed JSON abort without saving the project. Write settings through a
temporary file and rename. Replaying an already-saved operation must not reset
authentication or require another authorization.

Wrong: rely on the daemon user's Gemini settings to make a replicated project
authenticate. Correct: initialize the API authentication choice inside each new
project's isolated home, including every item in a batch.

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
is explicit and follows the existing native restart path. On completed or
partially cancelled batches with saved inactive projects, persist and deliver
one confirm/cancel prompt to the verified initiating owner. The warning explains
that confirming may interrupt this instance's active work; confirmation requests
the native restart immediately, without a second hidden busy gate. Cancellation
persists deferral and keeps saved projects. Persist the decision before requesting
restart; repeated/old/other-owner actions cannot request it again. Failed native
admission returns the prompt to a retryable state. An uncertain accepted restart
is not silently replayed. Completion notices have bounded durable delivery.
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
| Existing work during activation | Explicit confirmation warns and requests native restart; saved state retained |
| New Agy project with an effective API key | Isolated settings select Gemini API authentication |
| No active Agy key or a different agent type | No Gemini authentication settings generated |
| Existing explicit authentication / other JSON fields | Preserve the existing choice and unrelated values |
| Redirected settings path / malformed JSON | Reject before runtime mkdir or config append |

## Tests and Acceptance

Run `TestProjectCreation*` with race detection in CI, including real Feishu card
serialization -> callback -> Engine -> temporary config. The HTTP service and
registration endpoint are external fixtures in automated tests. A live official
authorization still requires the account owner's browser approval. Actual
mobile rendering, official-page name prefill, activation and model response
are separate acceptance evidence; never infer them from callbacks alone.

Run `TestProjectCreationAgy*` to cover template creation, global Providers,
per-item batch homes, replay, settings preservation and rejected paths. The
opt-in `TestProjectCreationAgyNativeAPIKeyAuthentication` uses
`CC_AGY_CREATION_TEST_EXE`, an isolated copied CLI and a synthetic loopback
Provider. It must receive an authenticated request and a successful model reply
without a `--settings` override or interactive OAuth; it does not test a live
Feishu registration or an external Provider's credentials.

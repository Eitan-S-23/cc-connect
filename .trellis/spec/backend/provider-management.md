# Native Provider Management

## 1. Scope

Project-local editing and batch removal through `/provider manage`. Shared global
definitions and other projects must remain unchanged.

## 2. Signatures

- `InspectProjectProviders(project) (*ProviderManageSnapshot, error)`
- `EditProjectProvider(project, ProviderEditRequest{ExpectedRevision, Name, BaseURL, APIKey})`
- `DeleteProjectProviders(project, names, expectedRevision...)`
- `Engine.SetProviderManageFuncs(inspect, edit, deleteBatch)`; delete takes names
  and the server-side expected revision.
- Exact native form actions: `edit-select`, `edit-submit`, `delete-preview`,
  `delete-confirm`, `cancel` under `/provider manage`.

## 3. Contracts

Use single/multi-select fields, not one button per provider. Forms bind to actor,
session, project, ID, step and expiry. Keys are accepted only on edit-submit,
never re-rendered, persisted as drafts or sent with cancel. Blank means retain.
Delete previews names, shared references and active-provider impact first.

The config lock covers read, revision validation, mutation and atomic save.
Revision includes credentials, provider order, active selection, refs and related
global definitions. Keep it server-side. A stale card must not overwrite a newer
key or delete a same-name replacement. Runtime publication follows durable save.
Only affected sessions/workspaces lose live processes or retry state; conversation
history and unrelated session identities remain. Shared edits create a local
override; shared deletes remove the local reference only.

Reconcile adapter environment precedence when editing URL/Key. Agy/Gemini use
GOOGLE_GEMINI_BASE_URL and GEMINI_API_KEY; Claude uses ANTHROPIC_*; Codex also
supports env_key and auth headers. Reject unsupported overrides before save.

## 4. Validation Matrix

| Trigger | Required result |
| --- | --- |
| Blank key | Preserve all original auth fields |
| Key-only concurrent change | CAS conflict; no save/runtime mutation |
| Duplicate submit | One durable effect |
| Wrong actor/expired ID | Visible rejection |
| Shared delete | Other projects/global definition unchanged |
| Save failure | Runtime and retry state unchanged |
| Unrelated workspace uses another API | Keep its process, ID and retry |

## 5. Cases

Base: select API, edit URL, save while retaining key. Good: remove several APIs
after one impact preview. Bad: edit Env while leaving an older effective key in
place or close every workspace merely because one API changed.

## 6. Required Tests

Run config CAS/shared-scope tests and core actor/expiry/runtime-isolation tests in
CI. `TestProviderNativeFormEngine_EditAndBatchDeletePersistWithoutLeakingKeys`
drives rendered Feishu cards through the real callback, Engine, temporary TOML and
runtime adapter. It must not call mutation helpers in place of callback delivery.

## 7. Wrong vs Correct

Wrong: validate the old preview outside the config lock, then overwrite a newly
replaced key. Correct: compare the exact revision inside the save transaction and
ask the user to reopen changed data. A callback regression is not native visual
acceptance; record published runtime and client rendering separately.

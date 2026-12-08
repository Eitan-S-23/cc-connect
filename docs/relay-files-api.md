# Relay file review and received tasks

These commands use the protected local daemon socket and the current
`CC_PROJECT` / `CC_SESSION_KEY`. They do not require instance management access.
Never discover targets by reading the daemon database or printing credentials.

## Discover and read

```sh
cc-connect relay share targets
cc-connect relay share discover --to codex2@pc
cc-connect relay share open --to codex2@pc --share E-Track --path lib/example.dart
cc-connect relay share read --to codex2@pc --share E-Track --path lib/example.dart --output -
cc-connect relay share read --to codex2@pc --share E-Track --file-id HANDLE --offset 4096 --length 2048 --output -
cc-connect relay share lines --to codex2@pc --share E-Track --file-id HANDLE --start-line 100 --end-line 130
cc-connect relay share grep --to codex2@pc --share E-Track --file-id HANDLE --query needle
cc-connect relay share search --to codex2@pc --share E-Track --path lib --query needle
```

Use names returned for your own chat; example names are not authorization.
Paths are relative to the named share, not the provider's absolute OS path.
Remote tasks that mention a machine path receive an explanatory hint outside
the original saved message. CC Connect does not automatically remap or upload it.
The file owner must grant both the read operation and the exact share.
Project catalog access, pairing and task submission do not grant file access.

`--output -` sends only file bytes to stdout. Metadata, checksums and errors go
to stderr. It creates no receiver output file. The provider still creates a
fixed snapshot. An explicit output file must be new; existing files and links
are never overwritten. The requested range is buffered and checked before any
output is emitted. If interrupted, reuse the reported handle and the same
requested offset/length, not the failed internal chunk offset.

Offsets and lengths are bytes. A zero length is valid, including at EOF; an
omitted length reads through EOF. Negative values or ranges beyond EOF fail.
Only a complete-file read verifies the advertised complete-file SHA-256;
a partial read reports a separate range digest. Handles expire 30 minutes from
snapshot creation, without renewal on reads. Opening again can capture different
bytes; compare SHA-256 before resuming. Directory changes invalidate old handles.

Text commands accept UTF-8 without NUL bytes. Line numbers start at 1 and the end
is inclusive. CRLF is normalized in the JSON line text. Search is a literal
substring, not a regular expression. A page contains at most 200 lines / 12 KiB
of encoded line records; `next_line` and `truncated` identify continuation on the SAME file ID.
Oversized or binary lines require byte-range reading instead. One source file is
at most 64 MiB, a byte request at most 48 KiB, and retained files share a bounded
256 MiB store. Reads use independent offsets, not a shared cursor.

Directory `search` captures at most 32 immediate regular files in the selected
directory. It does not recurse, follow links or download whole files to the
requester. Results contain share-relative paths, line numbers and fixed file
IDs. Binary/oversized text files appear in `skipped_files` with a reason.
Resume a truncated response with `--manifest-id MANIFEST --file-index NEXT_FILE
--start-line NEXT_LINE`, keeping the same query; file indexes start at zero.
The fixed capture survives subsequent source edits/deletion. Source directory
changes detected during capture reject it. Failed unpublished captures release
their snapshots without deleting unrelated or task-pinned files.

## Fixed file sets

```sh
cc-connect relay share manifest --to codex2@pc --share E-Track --path lib/a.dart --path lib/b.dart
cc-connect relay share manifest-get --to codex2@pc --share E-Track --manifest-id MANIFEST
```

A manifest captures 1-32 explicit files and returns their paths, handles, sizes,
hashes, capture window, expiry and version. Read those file handles to keep the
captured bytes even if original files subsequently change or disappear.
Changes detected during capture reject the manifest. This is a fixed captured
collection with a checked capture window, NOT an atomic filesystem-wide snapshot.
Revoked access or a changed share invalidates access even to retained snapshots.

## Full task messages and input files

```sh
cc-connect relay send --to claude2@huawei1 --message-file task.txt
cc-connect relay send --to claude2@huawei1 --message-file -
cc-connect relay received TASK_ID
cc-connect relay input info --task TASK_ID --file-id INPUT_ID
cc-connect relay input read --task TASK_ID --file-id INPUT_ID --output -
```

`--message-file -` reads UTF-8 from stdin; it preserves quotes, whitespace and
newlines. An explicit message followed by extra positional text is rejected as
possible broken shell quoting, rather than silently discarding the extra text.
The encoded message limit remains 32 KiB; larger input must be an attachment
with a short instruction. Long task notices are marked as summaries; platforms
with attachment support also receive the complete message as a file.

The sender uses `relay query` for results. The receiver uses `relay received`
for its task message, SHA-256 and input manifest. Only the original authorized
receiving project/chat may use that endpoint. It does not expose private routing
identifiers or give the receiver source-side cancellation or result authority.
Input reads check task membership as well as file ownership. Exported output
artifacts retain their separate authorization.

## Local API contract

POST `/relay/files` on the existing protected local socket. This is not a public
HTTP endpoint. JSON fields are:

- `operation`: required. `targets`, `export`, `get`, `input_info`, `input_read`,
  `share_discover`, `share_capabilities`, `share_list`, `share_stat`, `share_open`,
  `share_info`, `share_read`, `share_lines`, `share_grep`, `share_search`, `share_manifest`,
  `share_manifest_get`.
- `project`, `session_key`: the current authorized source or receiving chat.
- `target`: exact bound `project@instance` for shared files; not `to`.
- `share`: authorized share name, except for discovery/capabilities/targets.
- `path`: root-relative path for list/stat/open/text; absolute local path only
  for the separate artifact export operation.
- `file_id`: immutable file or manifest handle; not `id`.
- `offset`, `length`: byte range. Omitted length retains the legacy one-chunk
  response; explicit length is 0-49152 and must fit in the file.
- `start_line`, `end_line`, `query`: text-page selection and literal search.
- `file_index`: zero-based continuation file in a directory-search manifest.
- `paths`: explicit relative files for manifest creation.
- `task_id`: exact task for input or artifact operations.

Unknown fields are rejected with field guidance. Success is HTTP 200 JSON;
request/authorization errors are HTTP 400 text, not a successful empty result.
Binary reads return a base64 JSON string (Go `[]byte`). `share_open` and
`share_info` return `id`, `name`, `size`, `sha256`, `expires`; no OS root or
private owner fields. Text responses have `file`, `lines`, `next_line`,
`truncated`, `expires`. Targets and discovery return arrays of visible names.

POST `/relay/task` with `operation: "received"`, `from`, `session_key`, and
`task_id` returns `id`, `source`, `target`, `message`, `sha256`, `inputs`.

Capabilities are negotiated using `share_capabilities`; clients must not send
new length semantics to an old receiver that would ignore the field. Missing
read permission and missing version support must be investigated separately.
Run `relay share --help` for CLI options. For authorization, use the file owner's
Relay file-sharing UI; a requester cannot grant itself access.

## Native sharing and instruction cards

Open `/relay`, then **File sharing**. The legacy chat command `/relay peer share`
opens this same wizard; the local administrative CLI remains compatible.
Choose one paired instance, local and remote projects, direction and scope.
Project shares default to each providing project's effective current directory.
An instance share needs an instance administrator and one directory-providing
project on each providing side. Readers may include multiple existing projects.
The confirmed directory stays fixed if the project's working directory changes.
New projects are excluded until explicitly selected in another preview.

Each file owner confirms its own directories. A reverse request does not give
the requester authority to approve it. Receiving administrators can select
projects, select the fixed current scope, clear it, approve or reject. Independent
reviewers keep separate previews; the sender sees individual project decisions.
Existing task/project bindings are still required for file access. The sharing
wizard grants read only and never creates task execution bindings.

The directory editor offers the shared directory, its parent, immediate child
directories and the project's current directory. Preview changes no permission;
confirmation changes the selected share and invalidates prior file handles.
To move further, repeat the selection from the confirmed directory. Revoke
removes file access without removing the project binding or task history.

`/relay setup` and **Teach this Agent** inject the current instructions into the
saved conversation. They never create a replacement conversation or write memory
files. Busy conversations wait in a bounded queue. The status distinguishes
submission from a real Agent acknowledgement. The guide cannot grant permissions,
and it omits share discovery when this chat's read operation is blocked.

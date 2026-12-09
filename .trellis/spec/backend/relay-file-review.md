# Relay File Review

## Scope and signatures

`POST /relay/files` uses `relayFilesRequest` and rejects unknown fields. The
public CLI is `relay share`, `relay received` and `relay input`. Byte ranges
are implemented by `Store.ReadRange(owner, id, offset, length)`; legacy `Read`
retains single-chunk semantics. `Store.Text` and `SnapshotManifest` operate on
fixed provider snapshots. See `docs/relay-files-api.md` for the wire contract.

## Authorization and compatibility

Every remote share operation remains behind the authenticated peer read guard
and exact node/source/target/share selection. File owners include the root and
share revision; replacing a directory and changing back cannot revive handles.
Never expose raw Snapshot.Owner, private sessions or OS roots in API responses.
Discover only names granted to this source/target, after the read guard.

New range clients negotiate `share_capabilities` first. An old receiver must
not silently ignore length. Keep legacy share_read chunks for existing callers.
Only byte/text reads use the data queue; expensive review operations use bounded
file RPC slots. Reply payloads must remain within MaxFrame including JSON escaping.

The recipient API verifies the exact stored local target project/chat and its
current project administrator. It does not relax ownedTask's source-only gate.
Inputs require membership in this task plus matching pinned owner and task ID;
artifacts continue to use their separate scope and terminal-result rules.

## CLI contracts

`--output -` emits only verified requested bytes; diagnostics use stderr. It
creates no receiver output file, although the provider retains a snapshot.
Explicit outputs remain exclusive-create. Interrupted buffered reads emit no
bytes and give the same handle and requested range for retry. Partial range
hashes are not described as full-file verification. A zero length is valid.

Explicit message plus trailing positional text is rejected before any send.
`--message-file -` preserves UTF-8 stdin bytes and enforces the encoded wire size.
Long notices identify their summary and recipient retrieval command, and attach
the complete original task on file-capable platforms. Model input stays complete.

## Verification

CI covers stdout binary ranges, no shared cursor, interrupted recovery identity,
existing output preservation, receiver ownership, revoke and share revision,
large-file line extraction, search pagination, binary/oversized lines, and fixed
manifests across source changes and restart. The mutation regression restores
silent trailing-message discard and must fail before the fixed test passes.
Actual Feishu rendering and production file-sharing flows require separate evidence.

## Limits and failure behavior

Snapshots expire without sliding renewal. Text pages are bounded in line count
and bytes; unsupported text gets a byte-read instruction. Manifests are bounded
fixed captured sets with change detection, never atomic filesystem snapshots.
Missing version, missing authorization and unavailable handles remain errors,
not empty-success responses. Do not remove permission checks to make discovery work.

Peer read denial occurs before share lookup. The local file API must add the
already-bound target's instance-qualified name, required read operation and
file-owner authorization entry for both missing and explicitly denied grants.
Do not query or disclose private shares to construct that guidance. Preserve
offline, stale connection, missing share, unsupported operation and invalid
handle errors as their distinct failures. The CI mutation removes the API
decoration and must fail the real paired permission-denial regression.

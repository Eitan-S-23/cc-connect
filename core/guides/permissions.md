# Authority and files

Bindings are directional and chat-scoped. Live mode, project grants, supervisor
and ancestor ceilings, destination policy and adapter capabilities all apply.
Check advertised capabilities and existing authorization before dispatch.

The current Claude/Claude Code adapter supports ONLY --limit full, inheriting the
original conversation's native permissions; it does NOT support --limit readonly
or --limit workspace. Full is not a bypass and does not expand the authorized task
scope. A textual "read only" assignment is not an enforced filesystem sandbox.
Use readonly/workspace only on adapters that support those boundaries. If such a
boundary is required but unsupported, ask for approval or select a capable target.
Never silently retry a rejected restricted task as full or change native modes.
An answer cannot grant execution permission. Use supervised approval and escalate
missing user decisions.

Inspect cc-connect relay share capabilities --to TARGET and cc-connect relay share discover --to TARGET before remote file work. Use exact shares and relative paths with relay share --help. Reuse the same immutable file ID and byte range when resuming reads. Do not silently reopen expired snapshots. A local absolute path is not a remote input. Attach authorized inputs via relay send --input PATH. Never transfer secrets or infer file access from binding.

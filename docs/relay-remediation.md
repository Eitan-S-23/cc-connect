# Relay remediation implementation

This work implements the jointly reviewed 2026-12-06 v3 proposal. Design agreement
does not constitute implementation, native-client acceptance or deployment.

## Delivery contracts

- Bindings are directed relationships with independent source/receiver approval.
  All-to-all selection produces n(n-1) edges, excluding the same project identity.
  A coordinator cannot choose another project's chat or bypass a missing direct
  peer connection. Private topology and routes remain with their owners.
- Restricted execution uses a fresh isolated task session and an adapter capability
  contract. Unsupported backends/old peers reject restricted presets. Normal chat
  modes and existing legacy permissions are preserved explicitly.
- Batches, drafts, approvals and connection generations persist before publication.
  Retries continue unfinished edges; cancellation never silently removes already
  effective relationships. Different approval scopes never merge by union.
- A card navigation must commit the current selection before changing page.
  Callback actors, versions and original delivery routes are verified again.
- Pausing a connection is distinct from confirming a remote task has stopped.
  Unpairing retires trust, stale approvals and related bindings, retaining history.
- Release downloads retry only bounded transient transport failures, restart from
  the trusted origin, strip redirect credentials and verify complete bytes.

## Verification record

Implementation is in progress. Automated, native Feishu, published-runtime and
first-use environment checks will be recorded separately. No deployment or
acceptance success is implied by this document.

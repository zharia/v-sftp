# Local management protocol

The daemon owns the management service. The CLI, TUI and MCP adapter are clients of the Unix-domain socket; none may open or mutate the service database independently.

## Transport and trust boundary

- Unix-domain socket path: `ADMIN_SOCKET_PATH` (default `./data/admin.sock`).
- Socket mode is `0600`; its parent directory is created as `0700`.
- On Linux, mutation requests require a peer identity obtained from `SO_PEERCRED`. The daemon records the connecting UID in its audit log. Platforms without peer-credential support fail closed for mutations.
- The protocol is local-only. Do not expose it through TCP or forward it through an untrusted network.
- Request and response sizes and processing deadlines are bounded.

## Envelope

Every versioned request has `schema_version`, `request_id`, `operation` and an optional `payload`:

```json
{
  "schema_version": "1",
  "request_id": "agent-000042",
  "operation": "users.list"
}
```

Responses correlate to the request and contain either `data` or a structured `error`:

```json
{
  "schema_version": "1",
  "request_id": "agent-000042",
  "ok": true,
  "data": [],
  "error": null
}
```

Errors contain a stable `code`, human-readable `message`, and `retryable` flag. Unsupported versions and malformed request IDs are rejected.

## Operations

| Operation | Payload | Result |
|---|---|---|
| `users.list` | none | Credential-free user summaries |\n| `storage.inspect` | none | Storage backend, database health, root availability, and supported integrity/usage metrics |
| `users.set_disabled` | `{id, disabled}` | Account status changed |
| `users.set_permissions` | `{id, permissions}` | Permission bitmask replaced |
| `users.create_public_key` | username, display_name, group_name, public_key, permissions | New account ID |
| `users.create_password` | username, display_name, group_name, password, permissions | New account ID |

Permission bits are read=1, list=2, write=4, delete=8. Unknown bits are rejected. Credentials are never included in responses or audit records.

## Mutation safety

Mutation requests require a caller-generated request ID. The daemon scopes the idempotency cache by peer UID and request ID, binds each ID to the request fingerprint, and retains up to 1,024 successful mutation responses in memory. Reuse of an ID with different request content returns `REQUEST_ID_CONFLICT`. Retrying an identical request after a lost response returns the original response instead of creating a second account.

The cache is intentionally process-local: it protects retries during one daemon lifetime, not across restarts. Durable idempotency is a separate concern and must be backed by persistent storage before remote or long-running automation is introduced.

Every successful mutation emits an audit event containing the kernel-derived peer UID, operation, and target. Caller-supplied actor names are not accepted.

## Compatibility

Storage inspection is read-only. It does not reclaim staging data, expire leases, delete files, or repair the database. Fields for database-backed virtual-file and payload metrics are explicitly marked unavailable for filesystem storage; PostgreSQL reports connection health rather than claiming a SQLite-style physical integrity check.\n\nThe previous unversioned `snapshot` and `logs` requests remain supported for the existing CLI telemetry and TUI refresh path. New management clients must use schema version 1.

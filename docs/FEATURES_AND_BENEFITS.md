# v-sftp — capabilities, engineering progress and benefits

v-sftp is an open-source, self-hosted SFTP service written in Go. It retains SSH/SFTP at the protocol boundary and uses **Couchbase Lite C as its sole filesystem persistence engine**. File metadata is stored in documents; payload bytes are stored as Couchbase Lite blobs. SQL (SQLite or PostgreSQL) is reserved for account and authentication records.

This document distinguishes implemented capability from production acceptance. The current project posture remains **not approved for production** until the release gates are closed for an exact release candidate.

## The proposition

Secure file exchange should not require surrendering custody of data to an opaque managed platform. v-sftp is designed to run on infrastructure selected and controlled by its operator.

- Keep the SFTP clients, scripts and automation already in use.
- Isolate accounts behind virtual roots and explicit permissions.
- Keep filesystem metadata and file contents together in an embedded document database.
- Retain familiar SQL tooling for account and authentication records, without making SQL the filesystem data plane.
- Deploy as a conventional Linux process, hardened container or single-replica Kubernetes workload.
- Inspect the implementation, test strategy and production gates rather than relying on marketing assurances.

## Capabilities

### Protocol and identity

- SSH transport and standard SFTP operations.
- Password authentication using bcrypt hashes.
- SSH public-key authentication.
- Per-user virtual filesystem roots keyed by account ID.
- Explicit read, list, write and delete permissions.
- Persistent SSH host identity across restarts.

### Filesystem storage

- Couchbase Lite C is the sole filesystem persistence engine.
- One document represents each filesystem node; directories are represented as parent/child relationships.
- File payloads are stored as chunk-indexed Couchbase Lite blob references.
- Missing chunk indices represent zero-filled sparse regions; large logical sparse files do not require dense arrays of empty chunk references.
- Unchanged chunk references are reused when files are modified.
- Random-offset writes, append, truncate, sparse extension and read-your-writes are implemented in the storage adapter.
- Writers persist recoverable staging state on Sync and atomically publish complete content and metadata on successful Close.
- Open readers retain a stable document/blob snapshot across replacement and unlink.
- Couchbase Lite full-sync durability is enabled.
- SQL filesystem storage, backend selection, host-directory roots and migration/import machinery are out of scope.

### Linux FUSE

The Linux FUSE adapter exposes one account's virtual root as a local mount. It uses the same storage contract and Couchbase Lite database as SFTP. Implemented operations include metadata lookup, directory listing, chunk-backed reads, staged writes, read-your-writes, append, truncate, metadata updates, directory operations and transactional rename.

Writable FUSE remains separately gated. Mounted-kernel acceptance, forced-unmount recovery and concurrent SFTP/FUSE workloads must pass before it is treated as production-ready. FUSE is not enabled inside the standard SFTP container.

### Operations and deployment

- HTTP `/livez` liveness and `/readyz` readiness endpoints.
- Readiness checks both SQL account storage and Couchbase Lite filesystem storage.
- Graceful SIGINT/SIGTERM handling with bounded session shutdown.
- Non-root OCI runtime with a read-only root filesystem, dropped capabilities and minimal permissions.
- Kustomize Kubernetes base deployment with persistent Couchbase Lite state, SQL account storage and SSH host identity.
- Single-process/single-replica deployment profile while cross-process writer fencing and recovery remain unproven.

### Administration and agent integration

The administration workstream provides a daemon-owned management plane so people and automation share one authority for account changes.

- TUI for service overview, credential-free user inventory, active SSH connections, recent logs, permission editing and account creation.
- CLI for capabilities, service status, health, configuration inspection, storage diagnostics, connections, logs and account administration.
- Versioned JSON envelopes with request correlation and structured errors.
- Permission-restricted local Unix socket; Linux mutation attribution uses kernel peer credentials.
- MCP stdio adapter for account operations and read-only diagnostics. It does not open the database directly.
- Explicit confirmation for mutations and idempotent request IDs for safe retries.

Password creation through MCP places the password in tool arguments; use only with a trusted local MCP host that protects tool arguments and transcripts. The administration and agent integration is developed on its own workstream and is not automatically part of a released production build.

## Why these choices matter

| Benefit | Practical consequence |
|---|---|
| Data custody | Keep files, database, host keys and backups within infrastructure you control. |
| Protocol compatibility | Retain existing SFTP clients, scripts and automation. |
| Account separation | Give each account an isolated virtual root and explicit permissions. |
| Database-resident payloads | Keep metadata and file contents inside Couchbase Lite rather than scattering payload files across host paths. |
| Bounded data movement | Chunk-indexed blobs support targeted reads and updates without whole-file buffering. |
| Safer publication | Staging keeps incomplete uploads separate from the published file. |
| Inspectability | Architecture, tests, operational semantics and release gates are documented. |

## Engineering status

Implemented does not mean production-approved.

| Area | Implementation status | Acceptance boundary |
|---|---|---|
| SFTP service and authentication | Implemented | Protocol interoperability and security acceptance |
| Couchbase Lite document/blob filesystem | Implemented | Crash recovery, cross-process fencing and capacity acceptance |
| Sparse chunk references and staged publication | Implemented | Failure injection and concurrency evidence |
| Stable readers and rename semantics | Implemented | Full lifecycle acceptance |
| Linux FUSE adapter | Implemented, experimental | Mounted-kernel lifecycle and concurrent access acceptance |
| Health and readiness | Implemented | Deployment acceptance |
| OCI container | Build workflow configured | Clean-host runtime dependency and release-image acceptance |
| Kubernetes | Manifests provided | Live-cluster install, restore and rollback acceptance |
| Horizontal scaling | Not enabled | Cross-process Couchbase Lite coordination and shared host-key proof |

## Deployment profiles

### Linux host

Build with Go 1.25 or later, CGo enabled, a C compiler, and the pinned Couchbase Lite C development/runtime library. Configure through process environment variables or an optional `.env` file. SQL account storage defaults to SQLite; filesystem persistence uses `STORAGE_DB_DIR` and `STORAGE_DB_NAME`.

### Container and Kubernetes

The container build installs the Couchbase Lite C native runtime and builds with CGo enabled. Kubernetes persists the Couchbase Lite database directory (including blobs), SQL account database and SSH host key on one persistent volume. The default profile is single replica.

PostgreSQL changes only account/authentication persistence; it does not replace Couchbase Lite for filesystem data. Multiple processes or replicas are not supported until cross-process storage and lease/recovery behaviour is proven.

See [Kubernetes deployment](../deploy/kubernetes/README.md), [health checks](HEALTH_CHECKS.md), [Couchbase FUSE](COUCHBASE_FUSE.md), [test strategy](TESTING.md), [packaging](PACKAGING.md) and the [production go-live checklist](PRODUCTION_GO_LIVE.md).

## The larger benefit

Infrastructure is most useful when its operators can understand it, host it, recover it and change it. v-sftp aims to make secure file exchange more tractable through a familiar protocol, explicit identity boundaries, database-resident file content and visible operational limits.

The standard is useful capability, visible engineering and honest acceptance boundaries.

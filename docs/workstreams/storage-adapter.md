# Workstream: Couchbase Lite filesystem migration

**Branch:** `workstream/storage-adapter`  
**Status:** Migration in progress — Couchbase Lite C is the standard filesystem persistence engine  
**Predecessor:** `workstream/admin-tui`

## Decision

The filesystem data plane is standardised on **Couchbase Lite C**:
https://github.com/couchbase/couchbase-lite-c

SlateDB and SQL are not candidate filesystem engines. The old SQL-backed filesystem is a migration source only; it is not the destination architecture.

The Go application will call Couchbase Lite through a small, project-owned CGo bridge over the supported C API. Do not depend on the old third-party `couchbase-lite-cgo` project or represent Go bindings as officially supported by Couchbase.

## Target architecture

1. **SFTP and FUSE adapters** — protocol parsing, path validation, permissions and OS-specific behaviour.
2. **Application storage contract** (`internal/storage`) — account-scoped filesystem operations, metadata, stable readers, staged writers and explicit durability.
3. **Couchbase Lite adapter** — maps filesystem operations to document, blob, query and transaction operations.
4. **Couchbase Lite C** — embedded document database and its database-resident blob store.

Authentication and account administration remain in the existing account store for this migration. This does not make SQL the filesystem persistence layer.

## Data model

- One document per filesystem node, with opaque stable node ID, account ID, parent ID, name, path/index fields, node type, mode, size, timestamps and revision.
- File payload is represented by an ordered chunk array of Couchbase Lite blob references. Blob bytes live in Couchbase Lite's content-addressable blob store.
- Unchanged chunk references are reused when a file is modified; changed chunks become new blobs.
- Directories are documents with parent relationships. Namespace uniqueness and rename/delete invariants are enforced transactionally.
- A writer's staging state is represented in Couchbase Lite documents and blobs, not SQL tables or ordinary payload files.
- Reader handles retain a stable document revision and blob references for the lifetime of the open reader.

## Required semantics

The implementation must preserve the existing SFTP and FUSE behaviour:

- Stable node identity across rename.
- Atomic exclusive create and namespace mutation.
- Random-offset writes, append, sparse extension, truncate and read-your-writes.
- Stable random-access readers across concurrent replacement and unlink.
- Sync persists recoverable staged state without publishing it.
- Close atomically publishes complete content and metadata.
- Abort never publishes.
- Crash recovery identifies and reclaims abandoned writer stages.
- Unsupported UID/GID updates fail explicitly.
- Couchbase Lite database configuration uses full-sync durability for the filesystem data plane unless benchmarks and documented guarantees justify a different setting.

## Migration and retirement

The legacy SQL filesystem is retained only as a read-only migration source until import is verified. The migration must be explicit, restartable and idempotent:

1. Open the existing account database and enumerate each user's legacy filesystem nodes and chunk payloads.
2. Import directories and files into Couchbase Lite, streaming chunk data into database blobs.
3. Preserve paths, modes, sizes and timestamps; generate stable Couchbase node IDs.
4. Verify node counts, byte counts and per-file SHA-256 digests.
5. Persist a per-user migration completion marker only after verification.
6. Start SFTP/FUSE against Couchbase Lite only. Never fall back to SQL filesystem reads or writes.
7. After the migration path is proven against real fixtures and production-shaped data, remove the SQL filesystem implementation, its schema/migrations, and SQL-specific diagnostics. Keep account/authentication SQL separate.

No automatic destructive deletion of legacy data is permitted. The old database remains available for rollback until the operator explicitly retires it after verification.

## Implementation sequence

- [x] Audit protocol and FUSE persistence requirements.
- [x] Define the engine-neutral storage contract.
- [x] Select Couchbase Lite C as the sole filesystem persistence engine.
- [x] Remove the abandoned SQL revisioned-chunk schema experiment.
- [ ] Implement and test the minimal CGo bridge against the supported Couchbase Lite C API.
- [ ] Implement document, blob, query, transaction and reader lifecycle operations.
- [ ] Implement the Couchbase Lite filesystem adapter and shared contract tests.
- [ ] Move SFTP handlers to `storage.Filesystem`.
- [ ] Move Linux FUSE to `storage.Filesystem`.
- [ ] Add restartable SQL-to-Couchbase migration and integrity verification.
- [ ] Switch service configuration, health checks, packaging and deployment to Couchbase Lite.
- [ ] Remove SQL filesystem runtime code and SQL filesystem schema after migration acceptance.
- [ ] Run SFTP interoperability, FUSE, crash-recovery and OpenSSH benchmark suites.

## Constraints

- No new SQL filesystem schema, reader leases, chunk tables or SQL adapter work.
- No SlateDB or Hyrx++ dependencies.
- Do not store committed file payloads in ordinary filesystem files.
- Do not use an unsupported third-party Go binding.
- Keep the C API boundary small; do not leak CBL handles into SFTP/FUSE or the application contract.
- Do not claim the SQL filesystem is retired until the CBL backend is the only runtime filesystem backend and migration tests pass.

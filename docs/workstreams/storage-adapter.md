# Workstream: Application storage adapter

**Branch:** `workstream/storage-adapter`  
**Status:** Active — domain contract and SQL compatibility adapter committed; protocol call-site migration and contract tests in progress  
**Predecessor:** `workstream/admin-tui`

## Objective

Create one application-owned storage adapter that consolidates the virtual filesystem's real persistence requirements and isolates them from SQL, LSM, object-store and other database semantics.

The SFTP/FUSE application describes filesystem operations. A backend implements those operations. Backend-specific transactions, batches, key encoding, schemas, WALs, compaction, leases and durability handles remain inside that backend.

This workstream is deliberately prior to the SlateDB implementation. SlateDB is the target backend to evaluate once the contract is sound; this workstream must not encode SlateDB assumptions into the application contract.

## Current audit

The existing SQL filesystem is not an adapter. `databaseFileSystem` owns `*sql.DB`, SQL placeholder rewriting, prepared statements, chunk queries, staging writes, lease fencing, SQL transactions, schema assumptions and publication queries. SFTP handlers and the Linux FUSE implementation call that concrete type and its `dbWriter` directly.

Consequently, replacing SQL currently means rewriting protocol-facing code or duplicating filesystem behaviour. That is the coupling this workstream removes.

The filesystem persistence surface includes:

- Root initialisation and path/node lookup.
- Directory enumeration and creation.
- File reads, including bounded random-access reads.
- File creation and replacement, partial/random writes, append, truncate and read-your-writes.
- Writer exclusivity and concurrent-update conflict handling.
- Explicit sync, atomic close/commit and abort.
- Rename, unlink/rmdir and metadata updates.
- Recovery and reclamation of abandoned writes.

Account authentication and administrative SQL are outside this filesystem adapter initially.

## Contract

The first contract lives in `internal/storage`:

- `Filesystem`: application-level namespace and file operations, scoped to one account.
- `Metadata` / `Entry`: engine-neutral filesystem metadata and directory results.
- `Reader`: stable random-access view of a committed file.
- `Writer`: random writes, append, truncate, read-your-writes, metadata changes, sync, commit and abort.
- `WriteOptions` / `MetadataUpdate`: caller intent, not engine transaction instructions.
- `Durability`: backend's declared durability policy.

The contract intentionally has no `database/sql`, SQL statement, transaction, row ID, SlateDB handle, key-value batch or object-store type.

### Required semantics

1. A successful `Sync` makes accepted bytes durable in recoverable staging; it does not publish an incomplete replacement.
2. A successful `Writer.Close` atomically commits complete content and metadata, and waits for the backend's declared durability boundary.
3. A failed close must not expose a partial replacement; a previous committed file remains readable.
4. `Abort` never publishes staged data.
5. Readers see committed content, not another writer's incomplete state.
6. Implementations enforce namespace integrity, writer exclusivity and stale-update conflict handling.
7. Random-offset writes, sparse extension, truncation and append must preserve the existing SFTP semantics.
8. The initial compatibility implementation retains 32 KiB chunks and existing behaviour; this workstream does not tune performance.

## Implementation plan

- [x] Audit SQL coupling and identify application persistence operations.
- [x] Add the initial engine-neutral domain types and interface contract.
- [x] Add an initial SQLite/PostgreSQL compatibility adapter behind the contract (delegating to the existing implementation; not yet wired into protocol call sites).
- [ ] Make SFTP handlers depend on the contract rather than `*databaseFileSystem` / `*dbWriter`.
- [ ] Make FUSE depend on the same contract.
- [ ] Add reusable backend contract tests for namespace, read/write, random offsets, truncation, append, conflicts, sync/close, abort, rename and recovery.
- [ ] Separate SQL account/authentication storage lifecycle from filesystem storage lifecycle.
- [ ] Document configuration, migration and durability behaviour.
- [ ] Run core CI and the existing SFTP/OpenSSH comparison unchanged.
- [ ] Only after acceptance, implement the SlateDB backend against this contract.

## Design constraints

- Do not introduce Hyrx++ concepts or a generation-pointer architecture.
- Do not leak SQL or SlateDB semantics through the interface.
- Do not add SlateDB dependencies in this workstream.
- Preserve current SQLite/PostgreSQL data and behaviour; introducing the adapter must not require migration.
- Keep existing benchmark payloads, clients, runner and verification methodology.
- Avoid unrelated refactoring and do not claim performance gains without benchmark evidence.

## Acceptance

The workstream is complete when protocol-facing SFTP/FUSE code has no dependency on SQL or a concrete database filesystem, the existing SQL implementation passes the common contract tests, durability and failure semantics are explicit, and current correctness benchmarks pass.

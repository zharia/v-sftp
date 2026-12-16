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
- [x] Refine the engine-neutral contract: remove SFTP transfer-error hooks and writer-side rename/exclusive-reservation methods; expose writer state as a domain value; make exclusive creation a BeginWrite option; reject unsupported ownership updates.
- [x] Adapt the provisional SQLite/PostgreSQL bridge to the refined interface (still not wired into protocol call sites and not yet contract-conformant in identity/snapshot consistency).
- [x] Make SQL reads return content identity and metadata from one `UPDATE ... RETURNING` snapshot; preserve the numeric SQL row ID as the reader's opaque identity.
- [ ] Extend stable identity to `Stat`/`List`, and make blocking SQL operations context-aware before treating the bridge as conformant.
- [ ] Make SFTP handlers depend on the contract rather than `*databaseFileSystem` / `*dbWriter`.
- [ ] Make FUSE depend on the same contract.
- [x] Add a SQL-adapter regression test for metadata/content consistency on each newly opened reader and revision advancement.
- [ ] Add a regression test proving an already-open reader retains its original bytes and metadata across replacement; the current backend is known to fail this contract.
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


## Detailed call-site audit (16 December 2026)

The first interface draft is a domain starting point, not yet the final adapter boundary. The protocol and FUSE call sites reveal additional semantics that must be represented deliberately.

### SFTP requirements

`SftpHandler` currently calls concrete methods for read, write, stat, list, mkdir, remove, rename and setstat. Its open flags distinguish create, exclusive-create, truncate, preserve-existing and append. Append is not simply a generic random write: the current adapter serialises it through the writer's append operation.

Path cleaning and SFTP attribute decoding currently happen in or adjacent to the SQL implementation. These must be moved to application-level path/attribute handling. The storage interface should receive validated, canonical paths and typed metadata updates.

### FUSE requirements

`databaseFuseNode` and `databaseFuseHandle` also depend directly on `databaseFileSystem` and `dbWriter`. The required behaviour includes:

- Lookup and directory enumeration.
- Kernel-visible metadata and permission checks.
- Read-only handles and writable random-access handles.
- Read-your-writes for an open writable handle.
- Truncate and attribute updates against an open writer.
- Explicit flush/fsync.
- Commit on release.
- Exclusive create.
- Rename of an open file, including rebinding the writer to the new namespace path.
- Rename replacement semantics.
- A pending writer visible to getattr before the new file is committed.

These are filesystem application semantics, not SQLite semantics. The eventual adapter must provide them without exposing `*sql.DB`, SQL rows or engine transactions.

### Corrections to the initial draft

- `Metadata.ID` must be a stable backend-independent node identity, not a path. The current SQL schema's numeric IDs need a lossless mapping; a path must not be substituted as an identity.
- `Read` must return metadata and a reader from one consistent view. The first adapter's separate read/stat calls can race with rename or replacement.
- The adapter must preserve the full metadata that the backend actually stores. It must not fabricate UID/GID, access time or change time from modification time.
- `Writer.Close` is the commit boundary, but the interface must separately describe flush/fsync and abort semantics.
- Open-writer rename/rebind must be an explicit filesystem operation. A generic SQL adapter must not silently omit the current writer registry behaviour.
- Exclusive creation must be atomic with namespace reservation. A prior stat followed by create is not sufficient.
- Context cancellation must be propagated to blocking backend operations where supported, not merely checked once before a non-context operation.
- Account identity remains a scope supplied by the application; account/authentication SQL stays outside the filesystem data-plane adapter for the initial implementation.

### Contract refinement completed (16 December 2026)

The interface has now been narrowed to filesystem-domain operations. `Writer` no longer exposes `TransferError` (an SFTP transport concern), `ReserveExclusive` (exclusive reservation is part of `BeginWrite`), or `SetName` (open-writer rebinding is a filesystem namespace concern). FUSE-facing pending state is represented as `WriterState`, not a backend writer snapshot tuple. Metadata updates now explicitly reject unsupported UID/GID changes instead of silently reporting success. The SQL bridge's rename operation rebinds registered writers after the namespace move.

This is a contract refinement, not completion of the adapter. The current bridge still derives IDs from paths, performs `Read` and `Stat` separately, returns a no-op reader `Close`, and only checks context before invoking non-context SQL methods. Those are known conformance defects; protocol and FUSE callers remain on the concrete SQL implementation. No CI run was associated with either contract-refinement commit, and no test result is claimed.

### Revised implementation order

1. Finalise domain semantics from both SFTP and FUSE call sites.
2. Refactor the SQL implementation into an internal backend implementing those semantics, preserving existing transaction and lease behaviour.
3. Move SFTP and FUSE callers to the application contract.
4. Add shared contract tests, including open-writer rename, exclusive create races, read-your-writes and crash/durability semantics.
5. Verify no SQL types or statements escape into protocol/FUSE packages.
6. Run core CI and the unchanged OpenSSH comparison.
7. Implement SlateDB only after the compatibility adapter passes the same contract tests.


### Consistent read snapshot milestone (16 December 2026)

The SQL backend now has a `readSnapshot` operation. A single `UPDATE sftp_files ... RETURNING` statement obtains the row ID, size, mode, modification/access times and revision while updating access time. The lazy chunk reader then addresses content by that row ID. The adapter no longer performs a second path-based `Stat` after opening a reader, eliminating the pathname race between the read-open and metadata lookup.

The row ID is exposed as an opaque decimal string in `Reader.Metadata().ID`. This is stable across rename and changes when a file is replaced with a newly inserted row. `Stat` and `List` still use the older `os.FileInfo` path-based conversion and are not yet identity-conformant.

Added `storage_adapter_test.go` to verify read metadata, content on open, stable SQL node identity across in-place replacement, and revision advancement. This exposed an important remaining limitation: chunks are keyed only by file ID, and replacement overwrites those chunks in place. An already-open lazy reader therefore does not have true revision-level content isolation if the file is concurrently replaced. The current adapter does not claim otherwise. The contract's stable-reader guarantee remains unmet until the SQL data model can preserve old chunk views or the reader lifecycle can safely pin a consistent database snapshot.

The Core CI workflow now includes `workstream/storage-adapter` in its push branch filter. The workflow update itself did not produce a run because the preceding workflow revision did not yet include this branch. Subsequent commits have also not yielded a discoverable run through the commit-run query. No passing test result is claimed.


### Reader-isolation design investigation (16 December 2026)

The current SQL schema stores one mutable row per chunk, keyed by `(user_id,file_id,chunk_index)`. In-place publication updates those rows, while readers lazily fetch them by file ID. The `revision` on `sftp_files` is metadata only; it is not part of the chunk key or read predicate. Thus the row ID and metadata captured by `readSnapshot` prevent a path lookup race but do not freeze the content revision. The implementation comment has been corrected to state this distinction.

A long-lived SQL transaction per reader is not accepted as the default remedy: it pins a pooled connection for the reader lifetime, and SQLite's DELETE journal can make long-lived readers obstruct writer commits. Eagerly copying a whole file into process memory is also rejected because it makes memory proportional to file size and defeats bounded random access.

The next data-model investigation is therefore revision-aware chunk persistence. It must account for more than simple replacement:

- An unchanged chunk must remain readable by an older revision without being copied on every small update.
- A modified chunk must be written as a new immutable version.
- Truncation and sparse extension must prevent a newer reader from seeing bytes from an older tail.
- Unlink/replacement must not invalidate readers already opened against the prior node/revision.
- Old versions need a safe reclamation rule. Deleting them merely because the current metadata revision advanced is incorrect while readers remain open; retaining every historical version forever is not an acceptable production policy.
- SQLite and PostgreSQL must share the same observable contract without relying on backend-specific transaction lifetimes.

No schema migration or versioned-chunk implementation is claimed in this milestone. Before implementation, the design must settle the reader-lifetime pin/reclamation mechanism and the compatibility migration for existing chunk rows. The adapter remains provisional and SFTP/FUSE call-site migration remains blocked on this guarantee.


### Proposed SQL revision storage model (16 December 2026)

The implementation will use immutable chunk blobs plus revision-specific chunk maps, rather than copying chunk payloads on every file update or retaining a long-lived SQL transaction per reader.

Logical schema:

- `sftp_file_chunk_blobs(user_id, blob_id, content)`: immutable payload rows. Each changed chunk gets a fresh opaque blob ID; a payload row is never updated in place.
- `sftp_file_revision_chunks(user_id, file_id, revision, chunk_index, blob_id)`: maps a file revision and chunk index to an immutable payload blob.
- `sftp_file_reader_leases(user_id, reader_id, file_id, revision, lease_until)`: cross-process reader pins with database-clock expiry.

A successful replacement transaction creates revision N+1 by copying only the prior revision's *mapping rows* when the writer preserves the base, inserting fresh blob rows for staged chunks, and overlaying the new mapping rows. Truncation removes mappings beyond the new end and replaces a partial final chunk with a newly written immutable blob. A truncating create starts with an empty map. Payload bytes for unchanged chunks are shared; they are not copied. This trades O(number of chunks) mapping-row work per preserved update for bounded payload writes and straightforward random access. It is a deliberate first implementation, not an assertion that mapping-copy cost is optimal.

Reader open must atomically capture file metadata and insert its lease before a replacement or reclamation can pass the same file-row serialization point. Every read selects through the captured revision map. A process-wide lease manager renews active reader leases in batches; individual readers do not each own a heartbeat goroutine. Reader close deletes its lease. A crashed process leaves leases to expire. Lease renewal failure fails the reader closed rather than allowing reads from potentially reclaimed data.

Reclamation removes revision maps only when they are neither the current revision of a live file nor protected by an unexpired reader lease. Blob rows are removed only after no revision map references them. Unlinked files retain their revision maps while pinned readers exist; a later collector removes their maps and payload blobs after the last lease expires. No foreign key from revision maps to the live namespace row is used, because unlink must not invalidate an already-open reader.

Migration is additive and restartable: existing `sftp_file_chunks` rows are converted to blobs and revision-map rows for each file's current revision, in bounded per-file transactions. The legacy table is retained until all files are migrated and verified; only then may a later migration remove it. The schema version advances only after all required structures and data are present. Startup must not silently expose a mixed read path.

Implementation gates:
1. Add the new schema and idempotent migration with migration tests for SQLite and PostgreSQL-compatible SQL.
2. Implement atomic reader lease acquisition, renewal, close and expiry.
3. Switch reader queries to revision maps and prove replacement/truncate/unlink isolation.
4. Switch all write publication and direct truncate/setstat mutation paths to immutable blobs/maps.
5. Add bounded reclamation and failure/restart tests.
6. Remove legacy chunk reads only after all mutation paths and migration are verified.

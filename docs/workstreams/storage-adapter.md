# Workstream: unified Couchbase Lite persistence

**Branch:** `workstream/storage-adapter`  
**Status:** Unified Couchbase Lite account, authentication and filesystem implementation, including SFTP writer-open preflight removal, passed all eight repository-hosted acceptance workflows and the paired benchmark on commit `997bab821ce02a93e4450c445d3c699a2a3f8875`. Results and remaining namespace performance work are documented in [BENCHMARKS.md](../../BENCHMARKS.md).

## Decision

The filesystem data plane uses **Couchbase Lite C** exclusively:
https://github.com/couchbase/couchbase-lite-c

This is a new development. There is no production filesystem data to migrate and no legacy SQL filesystem to support. Account and authentication records now also live in Couchbase Lite; the separate migration utility imports existing SQLite/PostgreSQL account rows once and is not used by the daemon.

The Go application uses a small, project-owned CGo bridge over the supported Couchbase Lite C API. No abandoned third-party Go binding is permitted.

## Architecture

1. **SFTP and FUSE adapters** handle protocol, path, permission and OS-specific behaviour.
2. **Application storage contract** (`internal/storage`) defines account-scoped filesystem operations, metadata, stable readers, staged writers and durability semantics.
3. **Couchbase Lite adapter** maps that contract to documents, blobs and transactions.
4. **Couchbase Lite C** provides the embedded document database and database-resident blob store. Account documents, username indexes and the account-ID sequence share this database and its transaction coordinator.

No adapter above the storage contract may depend on Couchbase APIs. There is no SQL runtime backend, filesystem fallback, or backend-selection setting. The separate `v-sftp-migrate-accounts` utility is a one-time import path for legacy account databases.

## Data model

- One Couchbase Lite document per filesystem node, with stable opaque ID, account ID, parent ID, name, node type, mode, size, timestamps and revision.
- File contents are stored as a sparse map from chunk index to Couchbase Lite blob reference. Missing chunk indices represent zero-filled holes, so large sparse files do not allocate a dense array of empty chunk references. Payload bytes remain in Couchbase Lite's own blob store, not ordinary payload files.
- Unchanged chunk references are reused when content changes; changed chunks become new blobs.
- Directories are documents with parent-child relationships.
- Accounts are `account::user::<id>` documents; a SHA-256 username index and monotonic ID sequence with a sorted account-ID inventory are updated atomically with each account mutation. Listing follows actual IDs, so sparse legacy IDs do not cause a scan across numeric gaps.
- Writer staging state is represented in Couchbase Lite documents and blobs.

## Required semantics

- Stable node identity across rename.
- Atomic exclusive create and namespace mutation.
- Random-offset writes, append, sparse extension, truncate and read-your-writes.
- Stable random-access readers across concurrent replacement and unlink.
- Sync persists recoverable staged state without publishing.
- Close atomically publishes complete content and metadata.
- Abort never publishes.
- Startup recovery reclaims abandoned writer stages only after exclusive database-directory ownership is acquired.
- The embedded Couchbase Lite deployment is single-process per database directory; a kernel advisory lock prevents a second v-sftp process from opening the same directory or running recovery concurrently.
- Unsupported UID/GID updates fail explicitly.
- Full-sync durability unless measured results and documented guarantees justify another setting.

## Implementation priorities

- [x] Select Couchbase Lite C as the sole filesystem persistence engine.
- [x] Establish the engine-neutral storage contract.
- [x] Implement the project-owned CGo bridge and CI native dependency setup.
- [x] Implement Couchbase Lite document/blob filesystem adapter.
- [x] Route SFTP and Linux FUSE through the storage contract.
- [x] Remove SQL filesystem schema, runtime implementation, staging tables and migration machinery.
- [x] Add focused sparse extension, truncate/re-extend, stable-reader-after-unlink, and expired replacement-writer recovery tests; core CI #1166 passed on 2728bc61dac9.
- [x] Complete storage-contract concurrency acceptance for competing exclusive creates, directory creation, rename destinations and replacement writers; concurrent multi-process access remains intentionally unsupported and fenced by the process lock.
- [x] Verify staged-writer restart recovery, explicit abort, and stable reader lifecycle in storage contract tests (Core CI #1166 and current Core CI pass).
- [x] Renew active staged-writer leases during long idle sessions; focused tests cover new and replacement writer reservations.
- [x] Enforce single-process database-directory ownership with a kernel advisory lock; a separate-process acceptance test proves a second process is denied while the owner is alive and can acquire ownership after clean shutdown. Multi-process concurrent access is deliberately unsupported.
- [x] Verify SFTP upload/download, random-offset writes, append, truncate, exclusive create, rename, delete, disconnect rollback, and OpenSSH client interoperability (Integration and End-to-end acceptance pass).
- [x] Verify SFTP and FUSE adapters observe the same Couchbase documents and blobs through real adapter handles, including kernel-mounted FUSE acceptance on GitHub-hosted Linux.
- [x] Complete kernel-mounted FUSE acceptance and clean-host Debian package installation (CI acceptance passed on 402aa726).
- [x] Add cold Couchbase Lite whole-data-directory backup/restore utilities, checksum/path validation, and a real database round-trip test covering live-lock refusal, payload/account rewind, host-key restoration, and tampered-archive rejection (Core CI pass).
- [x] Add disposable kind-cluster deployment, PVC binding, SFTP account/file creation, cold PVC backup, post-backup mutation, full restore, and verification of the original file/account/host-key (live Kubernetes acceptance pass; latest run [#49903326003](https://github.com/zharia/v-sftp/actions/runs/49903326003)).
- [x] Move account/authentication persistence into the shared Couchbase Lite database; add stable account IDs, transactional username indexes, sorted sparse-ID inventory, mutations and restart persistence tests.
- [x] Add an idempotent SQLite/PostgreSQL legacy account importer preserving IDs, bcrypt hashes, public keys, permissions, disabled state and timestamps; remove SQL runtime configuration, DDL, PostgreSQL overlay and SQL-specific backup/restore logic.
- [ ] Repeat deployment and restore acceptance on the intended production host/cluster and its actual CSI/storage provider; repository kind acceptance does not validate that external environment.
- [x] Preserve the earlier full loopback SFTP/OpenSSH and Couchbase Lite microbenchmark baseline (run [#49900919453](https://github.com/zharia/v-sftp/actions/runs/49900919453)); this is historical evidence from before the account-store and shared-blob changes, not a benchmark of the current head.
- [x] Run and review paired SFTP/OpenSSH benchmark baseline #50023866321, including raw output and allocation/CPU profiles; results and remaining performance gaps are recorded in [BENCHMARKS.md](../../BENCHMARKS.md).
- [x] Re-run paired SFTP/OpenSSH benchmarks after removing the duplicate SFTP writer-open Stat preflight; include no-Full-Sync 4 KiB and 64 KiB upload diagnostics (workflow #50028102782).
- [ ] Reduce Couchbase Lite namespace-operation latency and repeated native document lookups without weakening transactional correctness or Full Sync durability.
- [ ] Repeat performance and capacity tests on intended production hardware before making service-level commitments.

## Remaining external acceptance

The unified account-store migration, sparse-ID inventory, shared-blob batching and writer-open preflight removal passed all eight repository-hosted acceptance workflows on commit `997bab821ce02a93e4450c445d3c699a2a3f8875`. The paired benchmark #50028102782 confirmed a materially narrower small-file gap; the remaining priority is Couchbase Lite namespace-operation overhead. The unchecked production items also require the intended host/cluster, its actual CSI/storage provider and target hardware, which cannot be truthfully completed by the disposable kind runner. The release-wide gates, evidence ledger and remaining P0/P1/P2 checks are tracked in [Production Go-Live Checklist](../PRODUCTION_GO_LIVE.md). Do not promote this branch as production-approved until those environment-specific gates have passing evidence and an explicit release approval.

## Constraints

- No SQL runtime persistence or backend selector.
- No migration framework or compatibility fallback.
- No SlateDB or Hyrx++ dependencies.
- No committed file payloads in ordinary filesystem files.
- No unsupported third-party Go binding.
- Keep CBL handles inside the native adapter boundary.

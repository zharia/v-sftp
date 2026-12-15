# v-sftp Roadmap

This roadmap prioritises a dependable SFTP storage foundation. Policy engines and external storage adapters remain out of scope until the foundation exit criteria below are met.

## Production release gate

The production approval checklist is maintained separately in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md). It covers security, filesystem confinement, host identity, database writer leases, atomic publication, protocol interoperability, operations, backups, packaging, and release-candidate evidence. The checklist is authoritative for go-live approval; implementation status in this roadmap is not sufficient evidence of production readiness.

**Current posture: NOT APPROVED FOR PRODUCTION.** Close all P0 gates and applicable P1 gates, then record exact-commit CI and operational acceptance evidence before tagging a release.

## Current foundation status

Completed implementation (subject to continued regression coverage):

- [x] SQL-backed virtual filesystem for SQLite and PostgreSQL.
- [x] Chunked file payload storage with bounded range reads.
- [x] Stable file identity for open readers across renames.
- [x] Metadata-only stat/setstat and directory subtree rename operations.
- [x] Bounded database-backed write staging and atomic publication on handle close.
- [x] Bounded 1 MiB write coalescing buffer and batched chunk persistence.
- [x] Seven-day staging lease timestamps and startup reclamation of expired staging rows.
- [x] CI storage benchmarks, including lwext4 on a RAM-backed block device.
- [x] Documented storage benchmark methodology and current write/read measurements.

## Outstanding work — storage foundation

### P0 — Correctness and concurrency

- [ ] **Prove staging lease safety across gateway instances.** Add multi-connection and multi-process tests for concurrent writes, lease refresh, startup reclamation, and a writer racing with reclamation. Reclamation must never delete a live writer's data. If the current timestamp-only lease cannot guarantee that invariant under transaction races, introduce an explicit lease/session ownership and locking protocol before enabling reclamation in production.
- [ ] **Define abandoned-upload lifecycle semantics.** Specify behaviour for client disconnect, process termination, failed final publication, retry, and expiry. Ensure incomplete uploads never become visible as completed files and failed publication remains recoverable until expiry.
- [ ] **Exercise concurrent SFTP readers and writers.** Cover independent files, simultaneous writes to the same path, readers holding a file open during replacement/rename, and concurrent directory mutations. Define and test the expected conflict semantics.
- [ ] **Verify SQLite and PostgreSQL parity.** Run the filesystem contract suite against both engines, including schema upgrades from legacy inline-BLOB databases, chunk migration, staging migration, rename/remove semantics, and transaction rollback paths.
- [ ] **Add end-to-end SFTP write-path tests.** Use an actual SFTP client/server session to test create, truncate, sequential and random-offset writes, sparse writes, overwrite visibility, disconnect, reconnect, and large-file transfers. Storage-unit tests alone do not verify protocol integration.

### P1 — Performance

- [ ] **Optimise directory listings.** Profile SQL query count, allocations, and latency for empty, small, and large directories. Remove N+1 queries where present; verify parent-path indexing and stable ordering. Add benchmarks for 100, 1,000, and 10,000 entries.
- [ ] **Evaluate SQLite durability/performance settings.** Benchmark WAL mode, synchronous settings, busy timeout, and connection-pool configuration. Preserve an explicitly documented durability guarantee; do not weaken durability merely to improve benchmark numbers. Verify settings on the actual opened database connection(s).
- [ ] **Benchmark concurrent workloads.** Measure mixed readers/writers, multiple independent uploads, same-directory listing during writes, and large sequential transfers for SQLite disk, SQLite memory, PostgreSQL, host filesystem, and lwext4 RAM block device where applicable.
- [ ] **Profile allocations and query/transaction counts.** Use benchmark and profiling evidence to target avoidable allocations, SQL round trips, lock contention, and chunk-copy overhead. Record before/after results in BENCHMARKS.md.

### P1 — Operational resilience

- [ ] **Make staging reclamation operationally complete.** The current cleanup runs during schema initialisation (normally startup), not continuously. Decide whether startup-only cleanup is sufficient or whether an explicit maintenance operation is required. If adding periodic cleanup, make it safe across multiple instances and observable; do not introduce a timer-based reaper without race-safe leases.
- [ ] **Test database failure and recovery.** Inject failures during chunk flush, final publication, commit, and database reconnect. Verify retry behaviour, staging retention, atomic visibility, and cleanup after recovery.
- [x] **Provide read-only storage diagnostics.** The CLI, doctor command and MCP adapter expose backend health and supported usage/integrity metrics without logging file contents or credentials. This does not replace the remaining performance and operational observability work.
- [ ] **Document backup and restore.** Specify consistent SQLite/PostgreSQL backup procedures, restore validation, schema migration expectations, and recovery of in-progress staging data.

## Foundation exit criteria

The storage foundation is ready for policy and external-adapter work only when:

1. SQLite and PostgreSQL pass the same filesystem contract and migration tests.
2. Staging reclamation is proven race-safe across concurrent gateway instances.
3. End-to-end SFTP tests cover normal, random-offset, interrupted, retried, and large writes.
4. Concurrent reader/writer and directory mutation tests pass reliably.
5. Performance work is benchmark-driven, with durability semantics documented and preserved.
6. Backup/restore and database-failure recovery procedures are documented and exercised.

### P1 — Local filesystem integration

- [x] **Linux FUSE read path.** Mount an individual database user's virtual root; enforce read/list permissions and expose metadata, directory traversal, and chunk-backed reads.
- [x] **Initial staged FUSE write path.** Support create, truncate-on-open, arbitrary-offset writes, flush/fsync staging, atomic publication on release, mkdir, unlink, and rmdir with account permission checks.
- [x] **Transactional FUSE rename.** Support same-mount file and directory moves, including subtree path updates, without copying payload chunks; reject cross-mount moves and unsupported rename flags.
- [x] **Non-truncating FUSE writes.** Preserve untouched database chunks and stage read/modify updates for arbitrary offsets; publish modified chunks atomically on successful release. SQLite and PostgreSQL contract tests cover preservation.
- [x] **FUSE read/write handles.** Support O_RDWR with account read/write permission checks and read-your-writes semantics for both in-memory and durably staged chunks.
- [x] **FUSE setattr.** Support mode changes, timestamps, truncation including size zero, and sparse extension transactionally; reject ownership changes because file UID/GID is not modelled.
- [x] **FUSE owner-mode enforcement.** Enforce owner read/write/execute bits in addition to v-sftp account permissions, without relying on kernel `default_permissions`.
- [x] **Open-file rename rebinding.** Rebind live writer paths after namespace moves so an already-open file remains writable and publishes at its renamed path.
- [x] **FUSE write contract implemented.** Create, truncate, arbitrary-offset updates, bounded staging, read-your-writes, append per open handle, optimistic stale-writer rejection, and atomic publication on successful release are implemented. A stale concurrent append handle fails with `EAGAIN`; callers reopen and retry. Transparent cross-process append serialization is intentionally not claimed.
- [ ] **FUSE lifecycle hardening.** Test process crash, unmount with open writers, failed release/publication, staging lease expiry, and concurrent SFTP/FUSE access before treating writable mounts as production-ready.
- [x] **Basic mounted FUSE integration.** On Linux when /dev/fuse is available, exercise mounted open/read, truncate-on-open writes, create/read/remove, rename, chmod, truncate-to-zero, and post-rename path resolution.
- [ ] **Extended FUSE integration coverage.** Add path isolation, sparse/range reads, large files, concurrent SFTP/FUSE readers, and unmount/restart recovery.

## Deferred

- Policy engine and fine-grained authorisation integration.
- External storage/data-plane adapters.
- Additional backend-specific optimisation beyond the foundation work above.

These are intentionally deferred until the foundation exit criteria are satisfied. Update this roadmap as work is completed; do not mark an item complete solely because its implementation exists—its acceptance tests and CI evidence must also pass.

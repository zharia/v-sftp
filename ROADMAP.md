# v-sftp Roadmap

The filesystem data plane is Couchbase Lite C exclusively. SQL remains only for account and authentication records. This is a new development: there is no production filesystem data to migrate and no legacy SQL filesystem to preserve.

**Current posture: NOT APPROVED FOR PRODUCTION.** The production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative.

## Completed foundation

- [x] Select Couchbase Lite C as the sole filesystem persistence engine.
- [x] Define an engine-neutral, account-scoped storage contract.
- [x] Implement the project-owned CGo bridge and CI native dependency setup.
- [x] Store filesystem nodes as Couchbase Lite documents and file payloads as database-resident blobs.
- [x] Implement staged writes, chunk reuse, random-offset writes, append, truncate and atomic publication.
- [x] Preserve stable node identity across rename and stable open-reader snapshots across replacement and unlink.
- [x] Route SFTP and Linux FUSE adapters through the same storage contract and database.
- [x] Remove SQL filesystem tables, runtime implementation, backend selection and migration machinery.
- [x] Reject unsupported UID/GID ownership updates explicitly.
- [x] Enable Couchbase Lite full-sync durability.
- [x] Verify sparse extension, truncate/re-extend, zero-fill and a 1 TiB sparse logical file without dense chunk allocation.
- [x] Verify staged-writer sync, abort, restart recovery, expired-stage reclamation and stable reader lifecycle.
- [x] Renew active staged-writer leases during long idle sessions.
- [x] Serialize writer close/write and append operations; verify concurrent append records exactly once under the race detector.
- [x] Enforce single-process ownership of each database directory with a kernel advisory lock. A separate-process acceptance test proves a second process is denied while the owner is active and can acquire ownership after clean shutdown. Concurrent server processes sharing one database are explicitly unsupported.
- [x] Verify SFTP upload/download, random-offset writes, append, truncate, exclusive create, rename, delete, disconnect rollback and OpenSSH interoperability.
- [x] Verify SFTP and FUSE adapter handles observe the same Couchbase Lite documents and blobs.

## Remaining acceptance work

### P0 — Filesystem integrity and protocol

- [ ] Close account-isolation and virtual-path confinement acceptance, including adversarial paths and Unicode names.
- [ ] Add failure-injection evidence for interrupted publication and native/database errors.
- [ ] Confirm rename, remove and replacement semantics with open readers and writers across protocol boundaries.
- [ ] Verify a second independent SFTP client and concurrent SFTP sessions.
- [ ] Exercise a real kernel-mounted FUSE filesystem: create, read, write, flush/fsync, release, rename, unlink, truncate, sparse reads, unmount and open-handle lifecycle.
- [ ] Verify FUSE restart/recovery and document its experimental status separately from SFTP readiness.

### P1 — Packaging and operations

- [ ] Clean-host install and runtime-link validation for each claimed package target.
- [ ] Validate Docker deployment with persistent Couchbase Lite state and account SQL storage kept separate.
- [ ] Validate Kubernetes single-replica deployment, persistent volumes, probes, shutdown and rollback.
- [ ] Verify a consistent backup/restore of the complete Couchbase Lite database and blob store, account database and SSH host identity.
- [ ] Document the exact durability boundary, recovery behaviour, capacity limits and supported single-process deployment model.
- [ ] Complete dependency/security review and release evidence.

### P2 — Performance and capacity

- [ ] After all outstanding P0/P1 acceptance workflows pass, run the full SFTP benchmark batch.
- [ ] Cover realistic file sizes, sequential and random I/O, small-file metadata workloads, concurrent clients, sustained transfers, CPU/memory use, database growth and recovery overhead.
- [ ] Publish raw measurements, environment metadata, repeatable commands and a concise results report.
- [ ] Tune chunk size or write coalescing only when benchmark evidence identifies a material bottleneck.

## Explicitly out of scope

- SQL filesystem storage or SQL filesystem schema.
- Filesystem data migration/import tooling.
- Runtime storage-backend selection or fallback.
- Host-directory roots or payload files outside Couchbase Lite.
- Multi-process or multi-replica access to one Couchbase Lite database directory.
- SlateDB and Hyrx++ storage dependencies.

Update this roadmap only when implementation and the corresponding acceptance evidence exist. A passing unit-test workflow is not, by itself, production acceptance.

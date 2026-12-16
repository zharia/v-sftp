# v-sftp Roadmap

The filesystem data plane is Couchbase Lite C exclusively. SQL remains only for account and authentication records. This is a new development: there is no production filesystem data to migrate and no legacy SQL filesystem to preserve.

**Current posture: NOT APPROVED FOR PRODUCTION.** The production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative.

## Completed foundation

- [x] Select Couchbase Lite C as the sole filesystem persistence engine.
- [x] Define an engine-neutral, account-scoped storage contract.
- [x] Implement the project-owned CGo bridge and CI native dependency setup.
- [x] Store filesystem nodes as Couchbase Lite documents and file payloads as database-resident blobs.
- [x] Implement staged writes, chunk reuse, random-offset writes, append, truncate and atomic publication.
- [x] Preserve stable node identity across rename and stable open-reader snapshots across replacement.
- [x] Route SFTP and Linux FUSE through the same storage contract and database.
- [x] Remove SQL filesystem tables, runtime implementation, backend selection and migration machinery.
- [x] Enforce explicit rejection of unsupported UID/GID ownership updates.
- [x] Enable Couchbase Lite full-sync durability.

## Remaining correctness and lifecycle work

### P0 — Storage contract

- [x] Verify sparse extension, truncate shrink/re-extend, and zero-fill semantics with focused tests, including a 1 TiB sparse logical file without dense chunk allocation (Core CI #1166 passed).
- [x] Verify open readers remain usable after unlink and replacement (Core CI #1166 passed).
- [x] Exercise abort, process restart, and recovery of expired staged writes (Core CI #1166 passed).
- [ ] Add failure-injection coverage for interrupted publication and native/database errors.
- [x] Add periodic lease renewal for idle active writers and focused tests for new-file and replacement-writer lease refresh.\n- [ ] Verify lease expiry/reclamation cannot delete a live writer across concurrent processes; do not claim multi-instance safety until demonstrated.
- [ ] Verify concurrent appends and writer close/write races under the race detector.
- [ ] Confirm rename, remove, and replacement semantics with open readers and writers.

### P0 — Protocol and adapter integration

- [x] Exercise SFTP create, append, random-offset write, truncate, rename, unlink, exclusive create, upload/download, and abrupt-disconnect rollback (Integration CI run 49861881673 passed; OpenSSH acceptance run 49861881680 passed).
- [x] Verify FUSE and SFTP adapters read and write the same Couchbase Lite database through their real file handles (Core CI run 49861881542 passed; kernel-mounted FUSE acceptance remains outstanding).
- [ ] Verify SFTP and FUSE concurrent access, restart recovery, and kernel unmount with open handles.
- [ ] Verify account isolation and path confinement at both protocol boundaries.

### P1 — Packaging and operations

- [ ] Build and package the supported Couchbase Lite C native runtime for each declared release target; reject unsupported cross-compilation combinations.
- [ ] Validate Docker and Kubernetes deployment with persistent Couchbase Lite state and account SQL storage kept separate.
- [ ] Verify backup/restore of the complete Couchbase Lite database, including its blob store.
- [ ] Record realistic sequential, random-I/O, small-file, and concurrent-client benchmarks.
- [ ] Document the exact durability boundary and recovery behaviour.

## Explicitly out of scope

- SQL filesystem storage or SQL filesystem schema.
- Filesystem data migration/import tooling.
- Runtime storage-backend selection or fallback.
- Host-directory roots or payload files outside Couchbase Lite.
- SlateDB and Hyrx++ storage dependencies.

Update this roadmap only when implementation and the corresponding acceptance evidence exist. A passing unit-test workflow is not, by itself, production acceptance.

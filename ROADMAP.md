# v-sftp Roadmap

Couchbase Lite C is the sole runtime persistence engine for accounts, authentication, filesystem metadata and payload blobs. A separate one-time importer reads legacy SQLite/PostgreSQL account databases; the daemon has no SQL runtime backend. This is a new development: there is no production filesystem data to migrate and no legacy SQL filesystem to preserve.

**Current posture: NOT APPROVED FOR PRODUCTION.** The production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative.

## Completed foundation

- [x] Select Couchbase Lite C as the sole account and filesystem persistence engine.
- [x] Define an engine-neutral, account-scoped storage contract.
- [x] Implement the project-owned CGo bridge and CI native dependency setup.
- [x] Store filesystem nodes as Couchbase Lite documents and file payloads as database-resident blobs.
- [x] Implement staged writes, chunk reuse, random-offset writes, append, truncate and atomic publication.
- [x] Preserve stable node identity across rename and stable open-reader snapshots across replacement and unlink.
- [x] Route SFTP and Linux FUSE adapters through the same storage contract and database.
- [x] Remove SQL filesystem tables, runtime implementation, backend selection and migration machinery; isolate legacy account import in a one-time tool.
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

The repository-hosted implementation and acceptance work for this workstream is complete. The exact implementation commit `79851973a2206965d24bd9d5e3fd0433b3714eed` passed all eight acceptance workflows: Core CI, SFTP integration, end-to-end/OpenSSH acceptance, kernel-mounted FUSE, container deployment, Kubernetes validation, live Kubernetes backup/restore, and package validation.

The only remaining gates are environment-specific and cannot be truthfully completed by GitHub-hosted CI:

- Repeat deployment, restore and operational acceptance on the intended production host/cluster and its actual CSI/storage provider.
- Repeat performance, capacity and soak testing on the intended production hardware before making service-level commitments.
- Complete release-owner approval, security/dependency review, release artefacts and rollback rehearsal as recorded in [the production go-live checklist](docs/PRODUCTION_GO_LIVE.md).

The full SFTP/OpenSSH comparison and Couchbase Lite benchmark batch is being rerun on the current workstream head; its raw artifact and result must be recorded before treating the refreshed benchmark evidence as complete. Repository CI success is not production approval. Writable FUSE remains experimental until separately accepted on the target host.

## Explicitly out of scope

- SQL filesystem storage or SQL filesystem schema.
- Filesystem data migration/import tooling.
- Runtime storage-backend selection or fallback.
- Host-directory roots or payload files outside Couchbase Lite.
- Multi-process or multi-replica access to one Couchbase Lite database directory.
- SlateDB and Hyrx++ storage dependencies.

Update this roadmap only when implementation and the corresponding acceptance evidence exist. A passing unit-test workflow is not, by itself, production acceptance.

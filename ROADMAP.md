# v-sftp Roadmap

**Current storage decision:** CompactFS is the standard filesystem engine for SFTP and Linux FUSE. Couchbase Lite remains the account/authentication store and the source for one-time legacy filesystem migration.

**Current posture: NOT APPROVED FOR PRODUCTION.** The [engineering audit and trackable acceptance register](docs/WORKSTREAM_AUDIT.md) records implementation findings and outstanding work; the production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative for release approval.

## Completed in the CompactFS adoption

- [x] Pin CompactFS as a Go dependency and implement the account-isolated storage adapter.
- [x] Preserve V-SFTP's staged-write publication contract using private temporary inodes and namespace rename.
- [x] Restore CompactFS's bounded decoded-chunk cache and read-ahead defaults.
- [x] Allow concurrent ReadAt calls on shared readers while preserving exclusive close semantics.
- [x] Add a daemon-lifetime manager that shares one CompactFS engine per account across concurrent SFTP sessions.
- [x] Route production SFTP filesystem operations through CompactFS.
- [x] Port Linux FUSE to the same CompactFS volumes and invalidate kernel dentries after atomic file publication.
- [x] Add a one-time legacy Couchbase filesystem migration utility with content and metadata verification, restart-safe identical-file handling, and conflict refusal.
- [x] Prevent daemon startup and direct FUSE mounts while legacy filesystem data remains unmigrated.
- [x] Configure persistent CompactFS storage for containers and Kubernetes.
- [x] Update backup/restore, release packaging, manuals and operator documentation for the two-store architecture.
- [x] Record paired end-to-end CompactFS/OpenSSH results and the remaining throughput gaps in [BENCHMARKS.md](BENCHMARKS.md).

## Remaining release work

A prior repository-hosted acceptance snapshot passed and is recorded in [the production go-live evidence ledger](docs/PRODUCTION_GO_LIVE.md). Subsequent implementation hardening is now complete on commit `9d667960e1b1973c82fc0456ddab150b4d731f17`; it has not yet been deliberately validated. One consolidated validation pass is deferred until the implementation is closed.

Repository-hosted CI is not production approval. The remaining release gates are:

- Perform target-host FUSE acceptance before enabling writable FUSE operationally.
- Complete production-hardware soak, capacity and durability verification.
- Rehearse clean install, upgrade, backup, restore and rollback on the target deployment platform.
- Close the remaining security, operations, packaging and SSH identity gates in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md).

## Data safety

Existing installations may have file payloads and namespace metadata in Couchbase Lite. The new SFTP and FUSE data paths use CompactFS and do not transparently read the old filesystem. Do not upgrade an installation with existing user files until `v-sftp-migrate-filesystem` has completed. Preserve a cold backup of the original data until post-migration SFTP reads and writes have been accepted.

The persistent data directory must contain the Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key. Backup and restore must treat these as one cold snapshot.

## Performance

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) showed 16 MiB uploads 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB uploads were 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH. These results support CompactFS as the standard filesystem engine without claiming superiority in every workload. The exact table and methodology are in [BENCHMARKS.md](BENCHMARKS.md).

## Explicitly deferred

- Concurrent SFTP-daemon and standalone-FUSE access, and multi-process or multi-replica access to one CompactFS account volume; current process locks intentionally enforce one owner at a time.
- Writable FUSE production enablement until target-host acceptance and separate approval.
- Removal of Couchbase Lite before account persistence has been moved to a replacement store.
- Production performance SLOs before target-hardware capacity and soak testing.

A passing unit-test workflow is not production acceptance.

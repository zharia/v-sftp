# v-sftp Roadmap

**Current storage decision:** CompactFS is the standard filesystem engine for both SFTP and Linux FUSE. Couchbase Lite remains the account/authentication store and the source for one-time legacy filesystem migration.

**Current posture: NOT APPROVED FOR PRODUCTION.** The production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative.

## Completed in the CompactFS adoption

- [x] Pin CompactFS as a Go dependency and implement the account-isolated storage adapter.
- [x] Preserve V-SFTP's staged-write publication contract using private temporary inodes and namespace rename.
- [x] Restore CompactFS's bounded decoded-chunk cache and read-ahead defaults.
- [x] Allow concurrent ReadAt calls on shared readers while preserving exclusive close semantics.
- [x] Add a daemon-lifetime manager that shares one CompactFS engine per account across concurrent SFTP sessions.
- [x] Route production SFTP filesystem operations through CompactFS.
- [x] Configure persistent CompactFS storage for containers and Kubernetes.
- [x] Add manager tests for account isolation, shared volume reuse and restart persistence.
- [x] Update backup/restore scripts and operator guidance to include the CompactFS volume tree.
- [x] Record paired end-to-end CompactFS/OpenSSH results and the remaining throughput gaps in [BENCHMARKS.md](BENCHMARKS.md).

## Remaining implementation work

1. **Filesystem migration utility:** import existing Couchbase Lite filesystem trees into CompactFS without data loss. It must be restartable, verify content, preserve directory structure and file metadata, and refuse destructive overwrite.
2. **Upgrade guard:** existing installations must not silently start with empty CompactFS roots while their files remain in Couchbase Lite. Require migration or an explicit clean-install path.
3. **FUSE acceptance:** complete kernel-mounted CompactFS acceptance on the current implementation and retain separate production approval for writable FUSE.
4. **Storage health:** report CompactFS filesystem health and Couchbase account-store health separately.
5. **Documentation and packaging:** remove stale claims that Couchbase Lite stores SFTP file payloads, update migration/restore/release instructions, and review the reduced native dependency footprint once FUSE is resolved.
6. **Acceptance:** pass core, race, SFTP, OpenSSH, container, Kubernetes, backup/restore and package workflows on the exact final migration commit.

## Data safety

Existing installations may have file payloads and namespace metadata in Couchbase Lite. The new SFTP data plane uses CompactFS and does not transparently read that old filesystem. Do not upgrade an installation with existing user files until the migration utility has copied and verified them. Preserve a cold backup of the original data until post-migration SFTP reads and writes are accepted.

The persistent data directory must contain the Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key. Backup and restore must treat these as one cold snapshot.

## Performance

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) showed 16 MiB uploads 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB uploads were 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH. These results support CompactFS as the standard filesystem engine without claiming superiority in every workload. The exact table and methodology are in [BENCHMARKS.md](BENCHMARKS.md).

## Explicitly deferred

- Multi-process or multi-replica access to one CompactFS account volume.
- Writable FUSE production enablement until target-host acceptance and separate approval.
- Removal of Couchbase Lite before account persistence has been moved to a replacement store.
- Production performance SLOs before target-hardware capacity and soak testing.

Update this roadmap only when implementation and corresponding acceptance evidence exist. A passing unit-test workflow is not production acceptance.

# Workstream: CompactFS filesystem adoption

**Branch:** `workstream/storage-adapter`  
**Decision:** CompactFS is the standard SFTP filesystem engine.  
**Transition:** Couchbase Lite remains the account/authentication store and the backend for the legacy Couchbase FUSE command. It is no longer used by SFTP file operations.

## Current architecture

1. SSH/SFTP authentication and account administration continue to use the Couchbase Lite account store.
2. SFTP filesystem operations use `internal/storage/compactfs`.
3. A daemon-owned `compactfs.Manager` keeps one engine open per account and shares it across concurrent sessions. This is required because CompactFS takes a process lock on each account's raw writeback store.
4. Each account's CompactFS metadata, immutable objects and raw writeback live below `FILESYSTEM_STORAGE_DIR`, isolated by a hash of the account ID.
5. The CompactFS adapter retains V-SFTP's staged writer contract by writing to private temporary inodes and publishing by namespace rename.

## Implemented in this adoption pass

- [x] Added a daemon-lifetime CompactFS manager with one shared engine per account.
- [x] Routed production SFTP session filesystem access through CompactFS.
- [x] Retained Couchbase Lite solely for account/authentication records and the explicitly named legacy FUSE path.
- [x] Added manager tests for shared engine reuse, account isolation, restart persistence and closed-manager behaviour.
- [x] Added `FILESYSTEM_STORAGE_DIR` to container, Kubernetes and example environment configuration.
- [x] Updated backup/restore scripts to validate and archive both storage roots inside the persistent data directory.
- [x] Updated README and backup/restore guidance to describe the split architecture.

## Required migration and acceptance work

- [ ] Implement a one-time Couchbase-filesystem-to-CompactFS importer. It must preserve directory structure, file bytes, modes and timestamps; be restartable; refuse destructive overwrite; and verify copied content before reporting completion.
- [ ] Make upgrade/startup behaviour explicit for installations with existing Couchbase filesystem content. Never silently present an empty CompactFS root as though it were the user's existing home directory.
- [ ] Port the legacy Couchbase FUSE adapter to CompactFS or explicitly retire the FUSE command and its native dependency.
- [ ] Update storage diagnostics to report CompactFS filesystem health separately from Couchbase account-store health.
- [ ] Validate CompactFS startup recovery and account volume lifecycle through full SFTP, disconnect, restart and deployment acceptance.
- [ ] Review and update release, package, backup, restore, Kubernetes and operational documentation for the two-store layout.
- [ ] Review whether Couchbase Lite can be removed after account persistence has been moved to a lightweight account store; this is not a prerequisite for CompactFS being the SFTP filesystem default.

## Data safety

Existing installations may have user files in Couchbase Lite. The new SFTP path does not read those files. Do not upgrade an installation containing user data until the importer has completed and the migrated files have been verified. Keep the original database backup until post-migration SFTP reads and writes have been accepted.

Backups must include the complete Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key. Both storage roots must be inside `V_SFTP_DATA_DIR` for the repository backup/restore scripts.

## Performance decision

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) shows large uploads at or above the OpenSSH baseline in several configurations: 16 MiB upload was 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB upload was 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH, with the largest download gap narrowing at 16 MiB. These results support adopting CompactFS as the standard filesystem engine; they do not claim that V-SFTP is faster than OpenSSH for every workload.

The paired CompactFS-versus-Couchbase storage microbenchmarks show CompactFS advantages in writes and warm directory listings, while Couchbase Lite retains read advantages in some tested paths. That is not a sufficient reason to retain Couchbase as the SFTP filesystem backend. The migration decision is based on the complete storage architecture and measured end-to-end behaviour, not a claim of universal microbenchmark superiority.

## Branch and release policy

Work only on `workstream/storage-adapter`. Do not create a new branch or pull request. Do not promote to the default branch without explicit authorisation. CI results must be reported against the exact tested commit; queued, cancelled and superseded runs are not passes.

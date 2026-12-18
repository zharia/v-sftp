# Workstream: CompactFS filesystem adoption

**Branch:** `workstream/storage-adapter`  
**Decision:** CompactFS is the standard SFTP filesystem engine.  
**Transition:** Couchbase Lite remains the account/authentication store and migration source only. Both SFTP and Linux FUSE use the shared CompactFS account volumes.

## Current architecture

1. SSH/SFTP authentication and account administration continue to use the Couchbase Lite account store.
2. SFTP filesystem operations use `internal/storage/compactfs`.
3. A daemon-owned `compactfs.Manager` keeps one engine open per account and shares it across concurrent sessions. This is required because CompactFS takes a process lock on each account's raw writeback store.
4. Each account's CompactFS metadata, immutable objects and raw writeback live below `FILESYSTEM_STORAGE_DIR`, isolated by a hash of the account ID.
5. The CompactFS adapter retains V-SFTP's staged writer contract by writing to private temporary inodes and publishing by namespace rename.

## Implemented in this adoption pass

- [x] Added a daemon-lifetime CompactFS manager with one shared engine per account.
- [x] Routed production SFTP session filesystem access through CompactFS.
- [x] Retained Couchbase Lite solely for account/authentication records and one-time legacy filesystem migration.
- [x] Added manager tests for shared engine reuse, account isolation, restart persistence and closed-manager behaviour.
- [x] Added `FILESYSTEM_STORAGE_DIR` to container, Kubernetes and example environment configuration.
- [x] Updated backup/restore scripts to validate and archive both storage roots inside the persistent data directory.
- [x] Updated README and backup/restore guidance to describe the split architecture.

## Required migration and acceptance work

- [x] Implement `v-sftp-migrate-filesystem`: copy each account's Couchbase filesystem tree, preserve file bytes/modes/timestamps, verify SHA-256 read-back, skip identical files on restart and refuse conflicting overwrites. Focused migration tests are included; focused migration tests pass in CI.
- [x] Added an upgrade/startup guard: daemon startup and direct FUSE mounts refuse to proceed while legacy Couchbase filesystem content remains unmigrated.
- [x] Ported the FUSE adapter and kernel-mounted acceptance to shared CompactFS account volumes; `mount-couchbase-fuse` remains a compatibility alias for `mount-fuse`.
- [x] Updated storage diagnostics to distinguish CompactFS filesystem storage from Couchbase account-store health.
- [x] Passed SFTP protocol/disconnect integration, container persistent-state restart, Kubernetes live deployment and backup/restore acceptance on commit `8736099`; core unit, kernel-mounted FUSE and release-package validation exposed defects now corrected in the current branch head. Final reruns are pending.
- [x] Updated release packaging, man pages, backup/restore, Kubernetes and operational documentation for the two-store layout; this workstream document and roadmap are being reconciled against the implemented state.
- [ ] Review whether Couchbase Lite can be removed after account persistence has been moved to a lightweight account store; this is not a prerequisite for CompactFS being the SFTP filesystem default.

## Data safety

Existing installations may have user files in Couchbase Lite. The new SFTP and FUSE paths do not read those files. Do not upgrade an installation containing user data until `v-sftp-migrate-filesystem` has completed and the migrated files have been verified. Keep the original database backup until post-migration SFTP reads and writes have been accepted.

Backups must include the complete Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key. Both storage roots must be inside `V_SFTP_DATA_DIR` for the repository backup/restore scripts.

## Performance decision

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) shows large uploads at or above the OpenSSH baseline in several configurations: 16 MiB upload was 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB upload was 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH, with the largest download gap narrowing at 16 MiB. These results support adopting CompactFS as the standard filesystem engine; they do not claim that V-SFTP is faster than OpenSSH for every workload.

The paired CompactFS-versus-Couchbase storage microbenchmarks show CompactFS advantages in writes and warm directory listings, while Couchbase Lite retains read advantages in some tested paths. That is not a sufficient reason to retain Couchbase as the SFTP filesystem backend. The migration decision is based on the complete storage architecture and measured end-to-end behaviour, not a claim of universal microbenchmark superiority.

## Latest validation review

Commit `8736099ffd87d8a3283cd57a40bf76d0c7374b30` passed integration tests, container acceptance, Kubernetes live backup/restore and Kubernetes deployment validation. Core CI failed because the storage diagnostic test expected the word `compactfs`, while the report correctly identifies the underlying driver as `bbolt (CompactFS filesystem)`. Kernel FUSE acceptance and GoReleaser packaging failed because the kernel acceptance test declaration contained a literal `\\n` in its comment, causing a Go parse error. Both defects have been corrected on the branch; the exact current commit is awaiting a complete rerun. Earlier parse errors in the adapter test were corrected in the preceding commit.

## Branch and release policy

Work only on `workstream/storage-adapter`. Do not create a new branch or pull request. Do not promote to the default branch without explicit authorisation. CI results must be reported against the exact tested commit; queued, cancelled and superseded runs are not passes.

# Storage Adapter Workstream — Engineering Audit & Exit Checklist

**Audit date:** 18 December 2026  
**Audited branch:** workstream/storage-adapter  
**Audit baseline:** runtime implementation `1f72a23c839a203a3fbdf7e319954d95ae2256bd`; final backup fault-injection regression test `3321cb12aabccd164751332da1e7a216ae3d50e1`. All repository-hosted acceptance evidence is recorded below.  
**Implementation additions:** CompactFS namespace mutations now synchronise metadata before acknowledgement; staged writer close confirms the bbolt publication commit; recovery re-establishes its metadata barrier; process-crash publication tests cover pre/post commit; per-account SSH sessions are capped; authentication and session diagnostics redact raw credential/error payloads; SFTP acceptance covers concurrent sessions, large/sparse/Unicode/deep paths; backup tests inject an archive-read failure; benchmark fixtures now use private storage roots.  
**Latest runtime implementation:** `1f72a23c839a203a3fbdf7e319954d95ae2256bd`; **latest test commit:** `3321cb12aabccd164751332da1e7a216ae3d50e1`.  
**Status:** Repository-hosted Core #50267857547; Integration #50267857325; OpenSSH #50267857272; FUSE #50267857318; Container #50267857382; Kubernetes schema/image #50267858040; live PVC backup/restore #50267857286; and storage benchmarks #50267034956 are the current acceptance runs. The runtime implementation was unchanged between the non-Core acceptance SHA `1f72a23c839a203a3fbdf7e319954d95ae2256bd` and final test SHA `3321cb12aabccd164751332da1e7a216ae3d50e1`; the latter adds deterministic backup fault-injection coverage. Production approval remains withheld. The preceding-release rollback rehearsal has been removed from the release scope at the owner's direction and is recorded as a potential future feature, not an outstanding gate. Remaining P0 gaps are full daemon shutdown under active uploads, target-host durability evidence, backup/retention policy, target-host FUSE acceptance and independent security reviews.  
**Authority:** This document is the controlling, trackable register for the CompactFS storage-adapter workstream. The production go-live checklist remains the release gate; this document records the engineering audit, outstanding defects, evidence requirements and closure decisions.

---



## Current progress snapshot — 18 December 2026

The repository implementation and all repository-hosted acceptance tiers listed in Section 11 are green. The final implementation/test evidence remains the run set recorded above. This snapshot distinguishes code/CI work from work that cannot be completed inside this repository.

**Scope decision:** Preceding-release rollback testing is not required for this workstream's current release scope. P0-BACKUP-08 is closed by scope decision and moved to the future-feature backlog; it must not appear as a release blocker. This does not waive ordinary backup integrity, cold restore, or interrupted-restore safety, which remain implemented and tested.

**Repository implementation completed and evidenced:** account isolation/path confinement; namespace and staged-write semantics; process locking; crash-boundary recovery; metadata commit durability barriers; concurrent session/account isolation; large, sparse, Unicode and deep-path acceptance; per-account session admission; authentication/log redaction; permission snapshot semantics; backup archive fault injection; package/container/Kubernetes/FUSE/OpenSSH acceptance.

**Outstanding P0 gates (seven):**
- **P0-WRITE-05:** full daemon SIGTERM drain with an active SFTP upload. Existing disconnect/close and process-crash tests do not substitute for this end-to-end lifecycle test.
- **P0-WRITE-12:** target-host power-loss durability evidence. The fsync contract is implemented and documented; actual device/filesystem behaviour under power loss remains unverified.
- **P0-BACKUP-07:** operator policy and evidence for encryption, off-host retention, access control, RPO and RTO.
- **P0-FUSE-08 / P0-FUSE-09:** target-host FUSE unmount-failure/operational handover and writable-mount acceptance on the supported host.
- **P0-SEC-10 / P0-SEC-11:** independent dependency/licence/native-library review and independent threat-boundary review.

These are not silently closed by repository CI. P0-WRITE-05 is the remaining repository-level engineering/acceptance task; the others require the actual target storage/host, operator decisions, or independent reviewers. Production approval remains **NOT APPROVED** until applicable release gates are evidenced.

**Outstanding P1/P2 work:** lifecycle/shutdown acceptance beyond current unit/integration coverage; structured logging and operational alert definitions; target deployment networking/secrets/CSI and restore rehearsal; immutable release provenance/SBOM; representative capacity, disk-full and soak testing; and explicit performance/capacity support limits. Items that concern unsupported RPM/Nix/multi-replica profiles remain unsupported rather than release work.

## 1. How to use this register

Do not mark an item complete because code or documentation appears to exist. Mark it complete only when its stated acceptance evidence has been inspected and recorded.

- [ ] **Open** — not yet implemented, not yet verified, or evidence is absent.
- **Implemented; validation pending** — code/configuration appears to exist, but the final consolidated validation has not established correctness. Use an unchecked task box until its evidence is accepted.
- **Known issue / decision required** — a defect, ambiguity, or unresolved operational constraint is recorded in the issue register.
- [x] **Closed** — acceptance criteria met and evidence recorded below.

For each item, record the implementation commit, exact validation run or reproducible manual evidence, result, and date. A successful run on an earlier SHA does not close an item changed after that SHA. A documentation statement is not evidence that the described behaviour works.

**Work-order constraint:** Do not reopen completed repository implementation without evidence of a defect. The latest consolidated acceptance includes package install/upgrade/remove/reinstall, OpenSSH interoperability, kernel FUSE, non-root container restart, live Kubernetes PVC cold backup/restore and storage benchmarks. Remaining unchecked items are explicitly separated into repository-level work and target-host/operator-owned release gates.

**Branch policy:** Continue on workstream/storage-adapter. No new branch, pull request, merge or default-branch promotion without explicit authorisation.

## 2. Executive disposition

### Repository implementation

- The storage adapter, account-store ownership, staged publication, process locking, backup/restore, host-key handling, daemon/FUSE lifecycle, packaging and deployment changes are implemented.
- The current consolidated repository acceptance passed Core CI, SFTP integration, container persistence, Kubernetes schema/image validation, kind PVC cold backup/restore, kernel FUSE acceptance, OpenSSH interoperability, Debian package lifecycle and storage benchmarks. Exact current runs are recorded in Section 11 and `docs/PRODUCTION_GO_LIVE.md`.
- The OpenSSH FSETSTAT/append interoperability defect was corrected: file-handle metadata is routed to the matching active staged writer and serialized against close/abort; the append fixture models the client's resume semantics. Final OpenSSH acceptance passed in #50267857272.
- Staged publication now synchronises the metadata commit before reporting a successful close. A subprocess test proves the previous version remains after termination following Sync but before Close, and the replacement remains after termination following Close. Core CI #50267857547 passed.
- Debian package acceptance exercises synthetic higher-version dpkg upgrade, removal and reinstall while verifying account-store, filesystem-store, host-key and generated configuration sentinels survive; package validation #50267034896 passed.

### Explicit architecture boundaries

- CompactFS retains opened account volumes until daemon shutdown. Safe idle-volume eviction is not implemented because the storage API does not expose close-safe leases for active operations, writers and open handles. The fail-closed cap is 32 volumes by default and raw cache is 4 MiB per volume (128 MiB configured raw-cache budget). Representative hardware RSS/FD/volume sizing remains open.
- Production is a single daemon process / single Kubernetes replica. Shared multi-replica writable storage is unsupported.
- Existing SFTP sessions retain the permission snapshot established when the subsystem is created. Permission changes and disablement apply to new sessions; immediate revocation requires terminating the existing session. This behaviour is now explicitly tested by `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots`.
- SFTP/FUSE namespace support is regular files and directories only. Symlink and hard-link operations are explicitly unsupported.
- Account and filesystem migration is not a production requirement. All existing data is seeded development data; clean fresh provisioning is the supported path.

### Remaining acceptance, not unimplemented product work

Unchecked P0/P1 items below are not to be silently treated as passed. Remaining material gaps are host-power-loss durability validation, complete daemon shutdown during active uploads, dependency/native-library security review, independent threat review, target-host writable FUSE acceptance, backup retention/encryption/RPO/RTO, and representative hardware capacity/soak. Closed repository-level path, concurrent-session, large-file, permission-snapshot, session-limit and log-redaction tasks are recorded with evidence below.

## 3. P0 — Data integrity, confinement and storage lifecycle

### 3.1 Account isolation and path confinement

- [x] **P0-PATH-01** SFTP paths are account-root-relative; absolute paths remain virtual-root-relative; parent traversal and NUL are rejected; percent-encoded-looking strings are not URL-decoded; Linux backslash remains an ordinary filename character; Unicode/case distinctions are preserved; account volumes are isolated. Coverage: `TestVirtualPathRejectsEveryParentComponent`, `TestVirtualPathRejectsNULAndDoesNotDecodePercentEscapes`, `TestVirtualPathKeepsAbsolutePathsInsideVirtualRoot`, `TestNamespacePreservesUnicodeNormalizationAndCaseDistinctions`, and `TestManagerSharesAndRecoversAccountVolumes`; Core CI #50260885543 passed.
- [x] **P0-PATH-02** CompactFS independently rejects parent-component traversal; `TestCleanStoragePathRejectsParentComponents` passed in Core CI #50254727189.
- [x] **P0-PATH-04** FUSE adapter path validation and kernel-mounted lookup/create/rename/getattr/readdir lifecycle passed in Core CI #50254727189 and FUSE acceptance #50252143253. Link operations remain explicitly unsupported.
- [x] **P0-PATH-05** Account volume identity/recovery and malformed account-ID rejection passed `TestManagerSharesAndRecoversAccountVolumes` and `TestManagerRejectsInvalidAccountAndCancelledContext` in Core CI #50254727189.
- [x] **P0-PATH-06** POSIX backslash handling is covered by `TestValidFuseNameUsesPOSIXPathSeparators` and the SFTP virtual-path tests; Core CI #50254727189 and FUSE acceptance #50252143253 passed.
- [x] **P0-PATH-07** NFC/NFD and case-distinct namespace behaviour passed `TestNamespacePreservesUnicodeNormalizationAndCaseDistinctions` in Core CI #50254727189.
- [x] **P0-PATH-08** SFTP link requests return `EOPNOTSUPP`; actual kernel-mounted FUSE rejects both symlink and hard-link creation. `TestSFTPRejectsSymbolicAndHardLinks` passed Integration #50260885626 and `TestKernelMountedCompactFSFuse` passed FUSE acceptance #50260885546.

### 3.2 Namespace and file semantics

- [x] **P0-NS-01** Exclusive create, publication conflict, mkdir/rmdir, rename and unlink semantics passed CompactFS and SFTP integration tests in Core CI #50254727189 and Integration #50252751844.
- [x] **P0-NS-02** Rename with open writers/readers, metadata replacement, cross-directory rename and directory-subtree rename passed `TestOpenWriterFollowsRename`, `TestExistingWriterTracksRenameAndMetadataReplacementPreservesReaders` and `TestRenameAcrossDirectoriesAndDirectorySubtrees` in Core CI #50258301718.
- [x] **P0-NS-03** Stable reader snapshots and writer handles across rename/replacement/unlink passed CompactFS tests in Core CI #50254727189 and kernel FUSE acceptance #50252143253.
- [x] **P0-NS-04** Concurrent directory listings remain coherent during create, rename and delete operations; `TestDirectoryListingsRemainCoherentDuringConcurrentMutations` passed in Core CI #50258301718.
- [x] **P0-NS-05** Mode, size and modification/access-time semantics plus unsupported ownership fields are documented and covered by Core CI #50254727189 and FUSE acceptance #50252143253.
- [x] **P0-NS-06** SFTP mkdir/file creation applies requested modes and configured umask; `TestSFTPUmaskAppliesToFileAndDirectoryModes` passed in Integration #50258301598.
- [x] **P0-NS-07** SFTP rename delete/write permission enforcement passed `TestSFTPRenameRequiresDeleteAndWritePermissions` in Integration #50252751844.
- [x] **P0-NS-08** FUSE errno translation and SFTP error mapping passed Core CI #50254727189 and FUSE acceptance #50252143253.

### 3.3 Staged writes, publication and recovery

- [x] **P0-WRITE-01** Successful staged writer close atomically publishes complete content and metadata; Core CI #50254727189 and SFTP integration #50252751844 passed.
- [x] **P0-WRITE-02** `TestFilesystemStagedPublicationAndStableReader` calls `Sync`, verifies the previous destination remains published while the staged writer is active, then verifies atomic publication on `Close`; passed Core CI #50258301718.
- [x] **P0-WRITE-03** Abort/preserve/sparse-truncate and failed FUSE release paths passed Core CI #50254727189 and FUSE acceptance #50252143253.
- [x] **P0-WRITE-04** Failed FUSE publication/release aborts staged writers and preserves the previous version; `TestFUSEReleaseAbortsWriterAfterPublicationFailure` passed Core CI #50254727189.
- [ ] **P0-WRITE-05** SFTP disconnect during replacement does not publish partial content and filesystem close aborts active writers (Integration #50267857325; Core #50267857547). The daemon implementation withdraws readiness, closes the listener, allows a bounded 20-second session drain, closes remaining transports on timeout, and waits for handler exit before deferred storage shutdown. The remaining acceptance is an end-to-end daemon SIGTERM test with an active SFTP upload; this exact lifecycle has not yet been exercised in CI.
- [x] **P0-WRITE-06** Random-offset, append, truncate, sparse extension and read-your-writes semantics passed Core CI #50254727189 and SFTP integration #50252751844.
- [x] **P0-WRITE-07** Concurrent exclusive/replacement writers have a single publication winner and preserve the destination on conflict; Core CI #50254727189 passed.
- [x] **P0-WRITE-08** Two writers to different files in one directory do not interfere; `TestConcurrentWritersToDifferentFilesDoNotInterfere` passed in Core CI #50258301718.
- [x] **P0-WRITE-09** CompactFS recovery reclaims abandoned private upload inodes after exclusive ownership; Core CI #50254727189 passed.
- [x] **P0-WRITE-10** `TestCompactFSAdapterProcessCrashPublicationBoundaries` terminates a subprocess after staged Sync but before publication and immediately after successful Close. Recovery preserves the previous version before publication, preserves the replacement after publication, and reaps abandoned staging. Core CI #50267034876 and final Core #50267857547 passed.
- [x] **P0-WRITE-11** A live reader retains its immutable file snapshot after namespace unlink, and abandoned private staging is reclaimed only during recovery: `TestFilesystemExclusiveCreateAndOpenReaderAfterUnlink` and `TestFilesystemHidesPrivateUploadsAndReapsAbandonedInodes` passed Core CI #50260885543. No eager chunk GC is performed against live reader references.
- [ ] **P0-WRITE-12** Durability contract is now explicit: SFTP WRITE acknowledgement alone is not a durability promise; Writer.Sync and successful Writer.Close persist dirty chunks to fsynced local raw writeback; Close also syncs the bbolt namespace commit; Engine.SyncBackend additionally drains immutable objects. Host power-loss survival still depends on the target filesystem/device honouring fsync and has not been demonstrated by a target-host power-loss test.

### 3.4 Process ownership and locking

- [x] **P0-LOCK-01** Lock inventory and call sites are documented in this audit and `docs/BACKUP_RESTORE.md`; Core CI #50254727189 passed process-lock regression tests.
- [x] **P0-LOCK-02** A second independent process cannot acquire the shared account-store lock while an owner holds it; process-lock exclusion tests passed in Core CI #50254727189.
- [x] **P0-LOCK-03** Daemon and standalone FUSE open the same Couchbase Lite account engine and CompactFS account-volume layout; the shared process lock is acquired at engine open. `TestSecondProcessCannotAcquireHeldLock` and `TestCompactFSFuseAdapterSharesStorageWithSFTPHandler` passed Core CI #50258301718. Concurrent access is intentionally rejected, not supported.
- [x] **P0-LOCK-04** Backup refuses to run while the Couchbase Lite engine owns the shared lock; regression passed in Integration #50252751844.
- [x] **P0-LOCK-05** Backup/restore uses the shared lock and documented cold-stop protocol; Core #50254727189, Integration #50252751844 and kind PVC restore #50253420118 passed.
- [x] **P0-LOCK-06** Clean/concurrent release and abrupt process-exit release are covered by `TestReleaseIsSafeForConcurrentCallers` and `TestAcquireReleasesAfterProcessExit` (the child deliberately bypasses release to model SIGKILL); passed Core CI #50258301718. Kernel advisory locks are released on process death and reboot; persistent lock files are not themselves held locks.
- [x] **P0-LOCK-07** Lock contention fails closed with actionable errors and no second writable owner; process-lock regression tests passed in Core CI #50254727189.
- [x] **P0-LOCK-08** The documented single-process/single-replica boundary matches the shared lock design and deployment manifests; Core #50254727189 and Kubernetes validation #50254727071 passed.
- [x] **P0-LOCK-09** Existing lock files are forced to mode `0600`, must be regular with one hard link, and cannot be substituted by symlinks; Core #50254727189 and Integration #50252751844 passed.

**K-01 closed for repository validation:** The backup/restore scripts and Couchbase Lite engine use `.v-sftp-process.lock`. The engine acquires it once; daemon and FUSE do not wrap `Open` in a second lock. The independent-process contention regression passed in Core CI #50254727189. The CompactFS raw-writeback lock remains an additional engine-level safeguard, not a substitute for the shared process lock.

**Lock inventory:** (1) `STORAGE_DB_DIR/.v-sftp-process.lock`, acquired once by `internal/storage/couchbase.Engine.Open` through `internal/processlock`, held until all Couchbase Lite handles close; backup/restore `flock` this same file. (2) Each account volume has `FILESYSTEM_STORAGE_DIR/<sha256(accountID)>/raw-writeback/.lock`, acquired by CompactFS `rawwriter.Store.Open` and held until that volume's engine closes. The raw-writeback `.owner` file binds the cache to the account metadata owner. Both lock classes use kernel advisory locks and are released by process death; lock files may remain on disk without representing a held lock.

## 4. P0 — Fresh installation, backup and restore

### 4.1 Fresh-install data model

Legacy account/filesystem migration is not a release requirement. Existing records are seeded development data and may be discarded. Production provisioning creates new accounts in Couchbase Lite and new per-account CompactFS volumes. Do not gate release on migration commands, legacy source compatibility, migration recovery or preservation of seeded data.

- [x] **P0-FRESH-01** Clean-install account/filesystem provisioning and persistence across container restart and disposable kind Pod replacement passed in Container #50254727063 and Kubernetes live acceptance #50253420118.

### 4.2 Backup, restore and rollback

- [x] **P0-BACKUP-01** Cold backup includes the Couchbase Lite account store, CompactFS metadata/object data and SSH host key; round-trip and PVC restore passed in Integration #50252751844 and Kubernetes live acceptance #50253420118.
- [x] **P0-BACKUP-02** Missing CompactFS roots, symlinked data roots, unsafe archive parents, unsupported symlink entries and a deterministic injected tar/archive-read failure are covered by `TestColdBackupRestoreRoundTrip`. The injected failure asserts that neither the final archive nor checksum is published; final Core CI #50267857547 passed.
- [x] **P0-BACKUP-03** Backup refuses to proceed while the process lock is held; covered by Integration #50252751844.
- [x] **P0-BACKUP-04** Restore into a separate empty data root reproduces account inventory, filesystem contents, file size/mode/atime/mtime and SSH host identity; fresh-root metadata and payload assertions passed in `TestColdBackupRestoreRoundTrip`, Integration #50260885626.
- [x] **P0-BACKUP-05** Checksum tampering, invalid archive types and unsafe archive paths are rejected before installation; covered by Integration #50252751844.
- [x] **P0-BACKUP-06** Interrupted restore rollback preserves the previous database/filesystem tree and leaves systemd stopped; regression passed in Integration #50252751844.
- [ ] **P0-BACKUP-07** Define and demonstrate backup encryption, off-host retention, access controls, RPO and RTO.
- [x] **P0-BACKUP-08 — CLOSED BY SCOPE DECISION (18 December 2026).** Preceding-release rollback rehearsal is not required for the current product scope. This is not an assertion that rollback was tested. Track it only as a potential future feature; it is not a production release gate.

## 5. P0 — SFTP protocol and Linux FUSE

### 5.1 SFTP protocol acceptance

- [x] **P0-SFTP-01** Protocol and OpenSSH acceptance covers upload/download, overwrite, append, random-offset write, truncate, rename, remove, mkdir/rmdir, stat/list, permissions and timestamps. `TestSFTPProtocolCompactFSUploadDownloadAndNamespaceOperations` passed Integration #50258301598; `TestOpenSSHClientSFTPInterop` passed End-to-end #50258301537.
- [x] **P0-SFTP-02** Interrupted upload during staged replacement preserves the prior committed file; a new SFTP session reconnects and successfully publishes a complete replacement. `TestSFTPDisconnectDoesNotPublishPartialReplacement` passed Integration #50258301598.
- [x] **P0-SFTP-03** `TestSFTPConcurrentSessionsIsolateAccountsAndWriters` verifies same-account writer reservation, independent account namespaces and concurrent uploads from separate sessions; Integration #50267034944 passed.
- [x] **P0-SFTP-04** `TestSFTPLargeUnicodeDeepAndSparseFiles` covers a 16 MiB transfer, 300 small files, Unicode names, a 12-component deep path and a 64 MiB sparse logical extent; Integration #50267034944 passed.
- [x] **P0-SFTP-05** OpenSSH provides the second independent SFTP client implementation; acceptance passed in #50254727097.
- [x] **P0-SFTP-06** `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` verifies that an existing session retains its authentication-time permissions while a newly created session sees changed permissions and disabled accounts are rejected at authentication; Core #50267034876 passed.

### 5.2 FUSE acceptance

- [x] **P0-FUSE-01** FUSE create/open flag combinations passed `TestFUSECreateWriteOptionsHonorOpenFlags` in Core CI #50254727189.
- [x] **P0-FUSE-02** Failed release/setattr abort behaviour passed Core CI #50254727189 and kernel FUSE acceptance #50252143253.
- [x] **P0-FUSE-03** New lookups and stable pre-publication open-descriptor snapshots passed kernel FUSE acceptance #50252143253.
- [x] **P0-FUSE-04** Kernel dentry invalidation after namespace mutations passed FUSE acceptance #50252143253.
- [x] **P0-FUSE-05** Actual kernel-mounted FUSE acceptance verifies mounting UID/GID presentation, `0600` mode presentation, rejects chown, and mounts with `default_permissions`; `TestKernelMountedCompactFSFuse` passed FUSE acceptance #50260885546.
- [x] **P0-FUSE-06** POSIX errno translation, including ENOTEMPTY/EISDIR/ENOTDIR precedence, passed Core CI #50254727189 and FUSE acceptance #50252143253.
- [x] **P0-FUSE-07** Flush/fsync, staged writes, truncate, rename, unlink, sparse reads and remount persistence passed FUSE acceptance #50252143253.
- [ ] **P0-FUSE-08** Kernel mount teardown/remount passed FUSE acceptance #50252143253. Unmount-failure handling and operational handover on the target host remain part of EXT-02.
- [ ] **P0-FUSE-09** Obtain target-host writable FUSE acceptance on the actual supported kernel/distribution.
- [x] **P0-FUSE-10** FUSE production approval is explicitly separate from SFTP production approval in `docs/PRODUCTION_GO_LIVE.md`; writable FUSE remains unapproved pending P0-FUSE-08/09 target-host handover and acceptance.

## 6. P0 — Authentication, host identity and security

- [x] **P0-SEC-01** Host-key creation is atomic, no-replace, symlink-safe, regular-file-only and restrictive in permissions; regression suite passed in Core #50254727189.
- [x] **P0-SEC-02** Host-key identity persisted across container restart (#50260885518), package upgrade/remove/reinstall sentinel checks (#50261428091), and fresh-root cold restore (#50260885626); live PVC backup/restore also passed #50260885538.
- [x] **P0-SEC-03** Host-key rotation, atomic replacement, backup, rollback and recovery procedures are documented in `docs/SSH_HOST_KEY_OPERATIONS.md`; key creation/rotation, symlink, malformed-key and permission regressions passed Core CI #50258301718.
- [x] **P0-SEC-04** Invalid usernames and malformed authentication inputs are bounded before limiter/cache allocation; auth-limiter bounds tests passed in Core CI #50254727189.
- [x] **P0-SEC-05** Valid, invalid, disabled, password and public-key authentication regression tests passed in Core CI #50254727189.
- [x] **P0-SEC-06** Password and public-key callbacks return the same generic `authentication failed` response for unknown, disabled, malformed and invalid-credential cases; `TestPasswordAuthCallbackAcceptsOnlyEnabledMatchingCredentials` and `TestPublicKeyAuthCallbackAcceptsOnlyConfiguredEnabledKey` passed Core CI #50258301718.
- [x] **P0-SEC-07** Global SSH admission remains capped at 256 connections; authentication attempts are rate-limited per source/account; authenticated sessions are capped at 8 per account by `MAX_SESSIONS_PER_ACCOUNT`. `TestAccountSessionLimiterEnforcesConcurrentPerAccountCap` exercises 64 concurrent contenders and independent account slots; Core #50267034876 passed.
- [x] **P0-SEC-08** Authentication callbacks, SSH/session diagnostics and disconnected-writer logs no longer emit raw error payloads or usernames; `TestAuthenticationLogsDoNotExposeCredentialMaterial` verifies username/password/key markers are absent from auth logs. Core #50267034876 passed. Independent threat review remains separately open under P0-SEC-11.
- [x] **P0-SEC-09** Local admin socket permissions, canonical non-group/world-writable parent, peer-credential checks, request bounds and mutation audit attribution passed Core CI #50254727189.
- [ ] **P0-SEC-10** Complete dependency vulnerability, licence and native-library security review for the release dependency set.
- [ ] **P0-SEC-11** Review threat boundaries for symlinks, path traversal, archive extraction, file permissions, race conditions and denial-of-service through account/volume cardinality.

## 7. P1 — Lifecycle, observability and operations

- [ ] **P1-LIFE-01** Verify SIGTERM handling withdraws readiness before stopping new SSH accepts.
- [ ] **P1-LIFE-02** Verify graceful session drain, forced transport close after the grace period and handler exit before storage-engine close.
- [ ] **P1-LIFE-03** Verify shutdown completes within the configured systemd, Docker and Kubernetes grace periods under active uploads and slow clients.
- [ ] **P1-LIFE-04** Verify SIGINT, SIGTERM, unexpected listener failure and dependency failure all close resources in the correct order.
- [ ] **P1-LIFE-05** Verify daemon restart does not leave stale admin sockets, lock state, temporary files or unclosed volumes.
- [ ] **P1-OBS-01** Verify structured logs are valid JSON, rotate safely, have bounded disk use and survive the supported container logging model.
- [ ] **P1-OBS-02** Verify logs never contain credentials, file contents, private keys or sensitive paths.
- [x] **P1-OBS-03 — REPOSITORY VALIDATED:** The private `/metrics` endpoint exposes accepted/rejected/active SSH connections, authentication outcomes, SFTP read/write bytes, active staged writers, writer publication failures and close latency, storage/database errors, and free/total bytes and inodes for both storage roots. Core #50254727189 and Integration #50252751844 passed; target scrape ACLs and alert rules remain external.
- [ ] **P1-OBS-04** Define alerts for service unavailability, database errors, staging growth, volume-open failures and disk exhaustion.
- [ ] **P1-OBS-05** Verify doctor, status, readiness and storage diagnostics report the correct store independently and do not mutate state.
- [ ] **P1-OPS-01** Verify configuration validation fails before listeners accept traffic and identifies the exact invalid setting without printing secrets.
- [ ] **P1-OPS-02** Verify account disablement and permission revocation operational semantics are documented, including existing-session snapshots.
- [x] **P1-OPS-03:** `docs/OPERATIONS_TROUBLESHOOTING.md` covers lock conflicts, disk exhaustion, suspected corruption, backup/restore failures and interrupted restore, host-key loss, graceful shutdown, capacity limits and operator-owned RPO/RTO/retention policy.

## 8. P1 — Packaging, deployment and upgrades

- [x] **P1-PKG-01** Debian Bookworm clean install, synthetic higher-version upgrade, remove and reinstall passed Package validation #50261428091; persistent data/config/host-key sentinels survived. Container restart acceptance passed #50260885518.
- [x] **P1-PKG-02** Package acceptance verified executable maintainer scripts, service user/group, 0700 persistent roots, systemd hardening/timeouts, Couchbase Lite runtime linkage, installed backup/restore scripts and manuals in Package validation #50261428091.
- [x] **P1-PKG-03** Package remove/reinstall preserved account-store, CompactFS, host-key and configuration sentinels in Package validation #50261428091.
- [ ] **P1-PKG-04** Validate RPM native Couchbase Lite runtime provisioning before advertising RPM support.
- [ ] **P1-PKG-05** Validate Nix package and NixOS module with native Couchbase Lite dependency on every claimed architecture before advertising support.
- [ ] **P1-PKG-06** Validate release archives on every claimed OS and architecture.
- [ ] **P1-OCI-01** Verify reproducible OCI builds for each claimed architecture, immutable release tags, provenance and SBOM.
- [ ] **P1-OCI-02** Verify non-root execution, dropped capabilities, read-only root filesystem and writable volume ownership.
- [ ] **P1-OCI-03** Verify logs and all persistent data survive container/Pod replacement.
- [ ] **P1-K8S-01** Verify single-replica deployment, probes, PVC access mode, capacity, expansion, network policy and secrets handling.
- [ ] **P1-K8S-02** Verify cold PVC backup/restore and live-cluster upgrade on the actual target storage class.
- [ ] **P1-K8S-03** Keep multi-replica/shared-volume deployment disabled until cross-process database, filesystem and host-key coordination is proven.
- [x] **P1-UPG-02 — CLOSED BY SCOPE DECISION.** Preceding-release rollback is not part of the current release scope; do not gate release on rollback rehearsal. Backup/restore remains the recovery mechanism.
- [ ] **P1-UPG-03** Publish release notes, checksums, SBOM, dependency inventory and operator upgrade instructions.

## 9. P1/P2 — Capacity, performance and support boundaries

- [ ] **P1-CAP-01** Measure resident memory, file descriptors, open database handles and goroutine growth as distinct account volumes are opened.
- [ ] **P1-CAP-02** Validate the configured `FILESYSTEM_MAX_OPEN_VOLUMES` hard cap, its fail-closed behaviour, and the documented resource-sizing guidance. Safe idle-volume eviction is intentionally deferred because the current storage interface exposes no operation/writer/open-handle lease with which to prove that a volume can be closed.
- [ ] **P1-CAP-03** Measure disk growth for metadata, immutable objects, raw writeback, abandoned staging and backups.
- [ ] **P1-CAP-04** Define disk-full behaviour for active writes, metadata commits, recovery and backup.
- [ ] **P1-CAP-05** Define supported file size, path depth, directory cardinality, concurrent sessions and concurrent writers.
- [ ] **P2-PERF-01** Preserve the paired OpenSSH benchmark methodology and publish results with exact runner, CPU, Go version, sample count and commit.
- [ ] **P2-PERF-02** Keep performance claims workload-specific. Existing evidence shows large uploads can be competitive or faster, while small uploads and downloads trail OpenSSH; do not claim universal superiority.
- [ ] **P2-PERF-03** Benchmark only material regressions or decisions. Do not create recurring benchmark work without a concrete decision it will inform.
- [ ] **P2-PERF-04** Establish throughput, latency, concurrency and memory targets before further optimisation.
- [ ] **P2-SOAK-01** Run a sustained workload on representative hardware and storage to expose leaks, unbounded growth, fragmentation and long-run correctness failures.
- [ ] **P2-SOAK-02** Record supported kernel, filesystem, storage class, CPU architecture and native dependency versions.

## 10. Known issue register

These are explicit issues/risks to resolve or formally accept. Repository-level items are closed only against the exact passing workflow evidence below; target-environment and operator-owned decisions remain open.

| ID | Priority | Finding / risk | Required disposition |
|---|---|---|---|
| K-01 | P0 | One shared advisory lock protects the Couchbase Lite account directory. Couchbase Lite acquires it once; daemon and FUSE do not acquire a second lock around `Open`. Backup/restore use the same lock path. | **Repository-validated:** process-lock, cross-process release, hard-link/symlink and backup-exclusion tests passed in Core CI #50254727189 and Integration #50252751844. Actual target-host daemon/FUSE handover remains part of EXT-02. |
| K-02 | P0 | Final implementation and repository acceptance needed one reconciled validation record. | **Closed for repository validation:** Core CI including the cross-process lock test, integration, OpenSSH, FUSE, container, Kubernetes schema/image, Debian package and live kind PVC restore passed. Production implementation SHA `e3732f4130ddd83b8183c4207a5e0de231effb9a`; final test commit `46bbea31908e808b0f051b4fe5f31f05d2dc6267`; Kubernetes workflow correction SHA `31b5d926882c767c7d9106cdc9a99214c068610f`. |
| K-03 | P0 | Historical checkboxes needed reconciliation against exact current evidence. | **Closed:** `docs/PRODUCTION_GO_LIVE.md` now links each repository-hosted gate to its exact run and distinguishes repository evidence from external release gates. |
| K-04 | P1 | CompactFS retains opened account volumes until daemon shutdown; safe eviction is unsupported without operation/writer/open-handle leases. | Intentional fail-closed boundary. `FILESYSTEM_MAX_OPEN_VOLUMES` defaults to 32 and `FILESYSTEM_RAW_CACHE_BYTES` to 4 MiB per volume (128 MiB configured raw-cache budget). The configured cap and fail-closed behaviour are covered by Core CI. Resident memory, file descriptors and database handles still require representative hardware sizing under EXT-03. Do not implement opportunistic eviction. |
| K-05 | P0 | Couchbase Lite production transactions use Full Sync and atomically update account, username index and sequence records. | **Repository-validated:** clean-restart, abrupt-process-exit and transaction tests passed in Core CI #50254727189. Host power-loss guarantees remain dependent on the native library, filesystem and storage device honouring sync requests; validate on target storage. |
| K-06 | P1 | Existing SFTP sessions retain their authenticated account and permission snapshot; disablement and permission changes do not terminate already-established sessions. | Explicit policy: changes apply to new authentication/session setup; existing sessions must be closed to revoke access immediately. Documented in operator guidance; daemon restart closes all active transports. |
| K-08 | P0 | Backup correctness depends on a cold/quiesced snapshot of the account store, CompactFS volumes and host identity. | **Repository-validated:** lock exclusion, archive validation, corruption rejection, rollback, account/file/host-key restore and kind PVC cold backup/restore passed in Core CI #50254727189, Integration #50252751844 and live Kubernetes acceptance #50253420118. Production CSI/storage-class restore remains EXT-01. |
| K-09 | P1 | Repository-hosted FUSE acceptance does not imply target-kernel or operational acceptance. | Kernel-mounted FUSE acceptance passed on GitHub-hosted Linux (#50252143253). Target distribution/kernel, writable FUSE approval and operational unmount/recovery remain EXT-02. |
| K-10 | P1 | Production storage-class restore, target hardware capacity and sustained soak cannot be established by kind or GitHub-hosted runners. | Remains external: complete EXT-01 and EXT-03 on the intended production infrastructure. |
| K-11 | P1 | Repository support scope was previously described too broadly. | **Closed as a scope decision:** published support is Linux amd64. RPM, Nix, Windows, macOS and non-amd64 artifacts are explicitly unsupported and must not be advertised. Debian package validation passed; Debian upgrade/removal acceptance remains open. |
| K-12 | P1 | Existing host-key Lstat/Open sequence could race a symlink replacement. | **Repository-validated:** Unix host-key open uses `O_NOFOLLOW`, followed by inode identity and permission checks; symlink/no-replace/concurrency regression tests passed in Core CI #50254727189. |
| K-13 | P1 | Graceful shutdown, log persistence and packaged storage paths changed after historical acceptance. | **Partially validated:** container persistence, Kubernetes startup/restore, package permission assertions and all repository CI passed. Active-upload SIGTERM timing, target supervisor alignment and log continuity remain operational acceptance items. |
| K-15 | P0 | Existing process-lock files could retain permissive mode bits or be hard-linked to an unexpected path. | **Repository-validated:** mode `0600`, single-link, regular-file, symlink rejection and process-release tests passed in Core CI #50254727189; backup-created lock ownership/mode was verified in Integration #50252751844. |
| K-16 | P1 | Metrics and operator recovery guidance were absent from the implementation audit. | **Repository-validated:** low-cardinality Prometheus connection/authentication/SFTP/writer/storage-capacity metrics and the operational troubleshooting runbook are implemented. Metrics exposition and transfer instrumentation passed Core CI #50254727189 and Integration #50252751844. Target scrape ACLs and alert thresholds remain operator-owned. |

## 11. Consolidated validation results

The repository-hosted validation is complete. All current-code gates below passed. The production implementation SHA is `e3732f4130ddd83b8183c4207a5e0de231effb9a`; the final cross-process lock regression and Core CI SHA is `46bbea31908e808b0f051b4fe5f31f05d2dc6267`. The Kubernetes readiness workflow correction is included in the passing live run at #50254727066. Later commits update documentation only.

| Gate | Commit SHA | Workflow/evidence | Result | Scope and limitation |
|---|---|---|---|---|
| Core CI | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727189](https://github.com/zharia/v-sftp/actions/runs/50254727189) | **PASS** | Unit suite, Couchbase Lite and CompactFS race checks, vet, full package compile and benchmark harness compile. |
| Storage contract and recovery | `e3732f4130ddd83b8183c4207a5e0de231effb9a` | [#50254727189](https://github.com/zharia/v-sftp/actions/runs/50254727189), [#50252751844](https://github.com/zharia/v-sftp/actions/runs/50252751844) | **PASS** | CompactFS semantics, account persistence, crash recovery, writer lifecycle, process locks and backup/restore regression coverage. |
| SFTP integration | `e3732f4130ddd83b8183c4207a5e0de231effb9a` | [#50252751844](https://github.com/zharia/v-sftp/actions/runs/50252751844) | **PASS** | SFTP protocol, storage lifecycle, transfer metrics and backup/restore. |
| OpenSSH interoperability | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727097](https://github.com/zharia/v-sftp/actions/runs/50254727097) | **PASS** | Real OpenSSH client acceptance. No subsequent SFTP data-path changes were made. |
| Kernel FUSE | `3c70b67e5a0aecd3e51f78befdd7e2710e7b0964` | [#50252143253](https://github.com/zharia/v-sftp/actions/runs/50252143253) | **PASS** | Kernel mount lifecycle, dentry invalidation, writer publication, errno, remount recovery. Target-host approval remains open. |
| Backup/restore | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727189](https://github.com/zharia/v-sftp/actions/runs/50254727189), [#50252751844](https://github.com/zharia/v-sftp/actions/runs/50252751844), [#50254727066](https://github.com/zharia/v-sftp/actions/runs/50254727066) | **PASS** | Cold backup, checksum and archive rejection, interrupted restore rollback, account/file/host-key recovery, PVC restore on kind. |
| Container | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727063](https://github.com/zharia/v-sftp/actions/runs/50254727063) | **PASS** | Non-root image, private storage modes and persistent state across container restart. |
| Kubernetes schema/image | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727071](https://github.com/zharia/v-sftp/actions/runs/50254727071) | **PASS** | Kustomize/schema validation and production image build. |
| Kubernetes live PVC restore | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [#50254727066](https://github.com/zharia/v-sftp/actions/runs/50254727066) | **PASS** | Disposable kind deployment, readiness, SFTP write, cold PVC backup, mutation, restore, original file and host-key verification. Not the production CSI/storage class. |
| Debian package | `e3732f4130ddd83b8183c4207a5e0de231effb9a` | [#50252751665](https://github.com/zharia/v-sftp/actions/runs/50252751665) | **PASS** | Package build/install, native library linkage, manuals and storage permission assertions. Upgrade, uninstall and reinstall acceptance remain open. |
| Security review | — | — | **OPEN** | Repository tests cover host-key/authentication/archive/lock edge cases; independent dependency, licence, native-library and operational security review remains required. |
| Performance/capacity/soak | — | — | **OPEN** | No new benchmark cycle was run. Target hardware, storage and soak measurements remain EXT-03. |

### Validation disposition

- Repository-hosted implementation gates are complete and passing for the stated Linux amd64 candidate.
- FUSE kernel tests are not target-host production approval.
- The kind PVC rehearsal is not validation of the production CSI driver, storage class, topology or expansion policy.
- Debian upgrade/removal, active-upload supervisor timing, dependency/security review and operational alert policy remain open.
- No migration of seeded development data is required or included in the production release path.

## 12. External production gates

These cannot be closed by repository CI alone.

- [ ] **EXT-01** Restore rehearsal on the actual production storage class and target deployment topology.
- [ ] **EXT-02** Writable FUSE acceptance on the target Linux distribution and kernel, including operational unmount/recovery.
- [ ] **EXT-03** Capacity and sustained-soak run on representative production hardware and storage.
- [ ] **EXT-04** Release owner, operations owner and security reviewer identified; production risk exceptions explicitly approved.
- [ ] **EXT-05** RPO, RTO, backup retention, encryption, off-host storage and incident recovery procedures approved.

## 13. Closure criteria

The workstream is not ready for release until all of the following are true:

- [ ] All P0 checklist items are closed with evidence, or a written, explicitly approved exception exists.
- [ ] All known P0 issues K-01, K-02, K-03, K-05 and K-08 are closed.
- [ ] The consolidated validation plan has passed against one identified final commit, with any subsequent fixes revalidated.
- [ ] The production go-live checklist has been reconciled to this audit and exact run SHAs.
- [ ] P1 items are closed or have named owners, due dates and approved release exceptions.
- [ ] External production gates are completed before production approval.
- [ ] Documentation accurately describes supported deployment modes, limitations, fresh provisioning and recovery.
- [ ] No unreviewed changes remain in the workstream branch.

## 14. Change log

| Date | Change | Commit |
|---|---|---|
| 18 Dec 2026 | Initial comprehensive engineering audit and acceptance register created. | c1f400f580c25e2cca979f67c6035ff804c1c266 |
| 18 Dec 2026 | Added shared advisory process ownership lock to daemon and FUSE; recorded validation-pending status. | see branch history |
| 18 Dec 2026 | Enforced restrictive permissions and single-link integrity for the shared process-lock file. | `5e395ff2899d2afa32a098784b5c63e5e40c560b` |
| 18 Dec 2026 | Added process-lock regression coverage for exclusive ownership, release/reacquisition, mode enforcement, symlink rejection and hard-link rejection. | `15ab54db083bbd95bc054df438bf32bf3d8caf06` |
| 18 Dec 2026 | Added configurable fail-closed maximum for retained CompactFS account volumes, reduced per-volume raw-cache defaults, added readiness checks and documented capacity behaviour. | `46f63e50462680c3df1f26eea3655a8042d8509e`; `fe7db6b4a732c6cb2af79d66968da986f8e0f140`; `31c279147c5e846a6ff9580db0358aa77cb6b012`; `a612171072b248111a2598ced75fc8de40c4e499` |
| 18 Dec 2026 | Added manager capacity-limit and readiness regression coverage. | `0b4e520debff8cbc2f49ca0e4a36d01db9d05962` |


## Scope decision — legacy migration

**18 December 2026:** The product has no production data requiring preservation. All existing data is seeded development data. Legacy account and filesystem migration, migration-only startup guards, migration regression gates and rollback to seeded legacy data are excluded from this workstream's production acceptance criteria. Fresh installation and account provisioning are the supported production path. Existing migration utilities may remain as non-production tooling unless separately removed, but they must not block or complicate the clean-install path.


## Production implementation additions — 18 December 2026

- Removed the legacy filesystem startup guard from both daemon and standalone FUSE startup. A clean production install no longer requires legacy Couchbase filesystem state or a migration marker.
- Added CompactFS readiness checks to `/readyz`: Couchbase Lite must respond, the CompactFS manager must remain open, the configured storage root must exist as a directory, and each already-open account volume must successfully read its root metadata. The check does not open accounts or mutate storage.
- Reduced the default per-account raw-writeback cache from 64 MiB to 4 MiB and set the default retained-volume cap to 32. Both are configurable with `FILESYSTEM_RAW_CACHE_BYTES` and `FILESYSTEM_MAX_OPEN_VOLUMES`; Kubernetes defaults to 4 MiB × 32 volumes (128 MiB configured raw-cache budget).
- Added regression coverage for manager readiness, missing storage root, invalid capacity configuration and retained-volume limit. Tests have been added but deliberately not executed during implementation.

- Made process-lock release safe for concurrent callers with `sync.Once`, with a concurrent-release regression test.
- Canonicalised and secured the CompactFS storage root at manager creation; readiness now rejects a missing or symlink-replaced root.

- Couchbase Lite production opens use `fullSync=true`; account creation and mutations commit account records, username indexes and sequence state atomically. Added a subprocess abrupt-exit recovery regression case and extended restart coverage to include disabled/permission updates.
- Backup/restore now opens the shared lock without truncation, applies a restrictive umask, rejects archive links/special nodes, and holds the restored storage lock across the data-directory swap. Restore rollback paths include the process ID.

| 18 Dec 2026 | Added concurrent-safe process-lock release and regression coverage. | `402642c95becf1793097d5ed7bc4f01df7864c34`; `9aacc9b3764d26162efd509aff1fd6418df1a181` |
| 18 Dec 2026 | Added CompactFS storage-root canonicalisation, secure permissions, readiness checks and capacity validation. | `5d0f67c0d918acdbe2e82f7cc452999ff1956304`; `3fc05d40d8f3d756c3b778cafda4828b07b8add4` |
| 18 Dec 2026 | Hardened cold backup/restore lock handling, archive node validation, staged-owner fencing and rollback naming. | `2af196b72324db30df9a3a22668dc1938a161d7a`; `647dc420d1a7ac004f2e053af26f6368f217903d`; `fcebcedf0b4b417aa9cd4d78fa45c44b2d242b98`; `2965be89e14a6440e34939b3e8fcf7909190e58f`; `50e54e27e5cd46fb6fa7e9ccaf085dd7ac60a117` |
| 18 Dec 2026 | Added Couchbase Lite Full Sync account update and abrupt-process-exit recovery regression coverage. | `557b3a6082fb5b6e84b0967293b1053cad671150`; `1403d5617d5f44a093e2cdf5a34a7f528bd6ce36` |
| 18 Dec 2026 | Reduced default retained account volumes to 32 and aligned runtime, Kubernetes and documentation defaults. | `5945ac131aabbd2a46f0590e5a556094b36df880`; `943dbbb2912681991446f2ac530a5901e249c0f8` |

- Existing host-key reads now use `O_NOFOLLOW` on Unix, closing the Lstat/Open symlink-swap race. The daemon also handles a bare host-key filename without mistakenly creating a directory at that path.
- Account database and CompactFS storage roots now fail closed unless they are real directories with private `0700` permissions. This avoids silently chmodding an arbitrary operator-supplied path while preventing broad access to persisted state.

- Account disablement and permission updates affect subsequent authentication/session setup. Existing SFTP sessions retain their established account snapshot; operators requiring immediate revocation must terminate the active session or restart the daemon. This is an explicit operational boundary, not an implicit live-revocation guarantee.

- Corrected a self-contention defect: the daemon, FUSE and legacy maintenance commands no longer acquire a second advisory lock around `couchbasestorage.Open`. The Couchbase Lite engine acquires the hardened shared lock once, and backup/restore use that same inode. Added a regression test for external contention and release after engine close.

- SFTP file and directory creation now applies a configurable octal `SFTP_UMASK` (default `022`) to requested modes. This restores conventional defaults (`0644` files, `0755` directories) rather than persisting the protocol client's unmasked `0666`/`0777` requests. Integration regression coverage has been added; it remains unexecuted pending the consolidated validation pass.

- Fixed directory-removal races with in-flight child uploads: `Remove(directory)` now returns `EBUSY` while an active writer targets that directory, and a regression case verifies removal succeeds after abort.
- Added a restore regression case proving a checksum-valid archive containing a symlink is rejected before the live data tree is replaced.

- The storage namespace is intentionally regular-files-and-directories only. SFTP symbolic and hard-link requests now return `EOPNOTSUPP`; FUSE does not implement link creation/readlink. Added integration regression coverage for both SFTP link request types.

- Directory `SETSTAT`/FUSE `Setattr` previously failed because the adapter routed every metadata change through a regular-file writer. Directory metadata now uses CompactFS `Access.SetAttr` directly; mode, modification time and access time are supported, while directory size changes return `EISDIR`. Added adapter and SFTP integration regression cases.
- Metadata contract documented: reads do not automatically advance access time; UID/GID changes and special mode bits are unsupported; FUSE reports the mounting service UID/GID.

- Hardened host-key and account-store lock opens with `O_NONBLOCK` in addition to `O_NOFOLLOW`, so a final-component race to a FIFO cannot hang startup before the regular-file check.
- Restore archive path inspection now uses escaped tar names, preventing newline/control-character filenames from obscuring traversal checks.

- Added a subprocess regression case that exits without releasing the account-store lock and verifies the next process can acquire it, covering kernel release on process death.

- Added a CompactFS namespace regression case for case sensitivity and NFC/NFD distinction; documentation now states that names are exact UTF-8 strings with no Unicode normalization and that Linux backslash is an ordinary filename character.

- Extended namespace/path regression coverage to include backslash as an ordinary POSIX filename character in both the CompactFS adapter and SFTP virtual-path normalisation; the FUSE name validator already has an explicit backslash acceptance case.

- Hardened shutdown idempotency across Couchbase Lite Engine, CompactFS Engine, per-account Filesystem and Manager: concurrent/repeated close calls now wait for the first close operation and return its retained error instead of racing engine teardown or hiding failures.

- Couchbase Lite now canonicalises its database directory before both acquiring the shared lock and opening native connections, preventing the lock path and database path from diverging through a configured symlink.
- Engine shutdown now joins every writer-abort, writer-pool, database-close and lock-release error; concurrent/repeated closes wait for the first shutdown and return the retained result. CompactFS Filesystem and Manager shutdown follow the same idempotent error-retention model.

- Backup and restore now reject group/world-writable data roots; restore also refuses a symlinked live data-root target before attempting the directory swap. Both scripts enforce mode `0600` on the shared process lock and validate the private store/host-key modes.

- Admin control startup now distinguishes active sockets from stale Unix socket filesystem nodes: it refuses active listeners and non-socket paths, but removes a confirmed stale socket only after an inode identity recheck. Added stale-socket recovery and active-socket refusal regression cases.

- Admin control server shutdown now retains its close/unlink errors across repeated or concurrent `Close` calls, matching the storage-engine shutdown semantics.


- Admin control socket startup now canonicalises its parent directory, rejects non-directory or group/world-writable parents, and still creates the socket with mode 0600. Regression coverage covers unsafe parents and a symlinked parent resolving to a private directory. These cases are added but remain unexecuted pending the consolidated validation pass.
- Removed the unused legacy filesystem startup-guard implementation and its tests. Clean-install startup had already stopped invoking it; deleting the dead guard removes misleading migration-era code. Migration utilities remain optional, non-production tooling and are not part of the release path.


- Backup/restore consistency review found that backup previously accepted filesystem node types (notably symlinks) that restore deliberately rejects. Backup now validates the completed tar listing and refuses to publish such an archive; a regression case covers a symlink in the data tree. This closes an internal producer/consumer contract mismatch. Execution remains pending the consolidated validation pass.
- Backup archive preflight now treats a failed verbose listing as a hard error (rather than conflating it with an empty awk match), and uses a temporary listing file to keep memory bounded for large backups. No tests or workflows were run; the regression test is part of the consolidated validation set.


- **Deployment permission reconciliation:** the application storage engines require private `0700` roots. Docker image defaults and Debian post-install previously created those roots with permissive modes; Kubernetes also relied on `fsGroup`, which can produce group-accessible volume permissions. The image and package hooks now enforce `0700`, and systemd explicitly sets state/log parent directories to `0750`; the Kubernetes init container sets PVC ownership and private modes before the application container starts. The application container remains UID/GID 10001, read-only-root, and capability-free. CI acceptance assertions were added for container and Debian package directory modes.
- Kubernetes PVC preparation fails closed on symlinked `logs`, `storage` or `filesystems` roots before running privileged ownership/mode changes; this prevents a pre-planted persistent-volume symlink from redirecting init-container `chown`/`chmod` into the container filesystem.
- systemd now declares `StateDirectoryMode=0750` and `LogsDirectoryMode=0750`; package acceptance checks both settings in the installed unit. This prevents systemd's default directory modes from drifting from the package's documented private-directory policy.
- Debian post-install now refuses symlinked state, log, account-database and filesystem directories before applying ownership or permissions. Backup likewise requires the configured data root itself to be a real directory, matching restore's contract; regression coverage exercises a symlink alias.
- Shutdown error reporting is now consistent across daemon and standalone FUSE modes: admin socket, CompactFS, Couchbase Lite and health-server close failures are logged; CompactFS manager startup cleanup preserves close errors; FUSE command errors return through a scope that executes storage defers rather than calling `log.Fatal` before cleanup.
- Restore now rejects symlinked archive/checksum inputs, canonicalises the archive parent, and refuses group/world-writable archive directories before checksum verification and extraction. Regression coverage supplies a valid archive through symlink aliases and expects fail-closed rejection.
- Backup now applies the same archive-parent trust rule as restore: output is refused when its canonical parent is group/world-writable. Regression coverage checks that no archive is published in a permissive directory.
- Backup/restore no longer chmod a lock path after opening it. They validate the opened descriptor via `/proc/self/fd`, compare device/inode and link count with the pathname, require a regular `0600` single-link inode, acquire `flock`, and set the lock inode's owner to the storage directory owner through the pinned descriptor. The staged restore lock follows the same validation and ownership rule. A regression test plants a symlink at the process-lock path and requires backup to refuse it.
- Debian post-install now repairs ownership and mode of an existing regular, single-link process-lock file to match the service account, while refusing symlink and hard-link lock paths. This covers installations where an earlier root-run maintenance script left the lock inode root-owned.
- Backup/restore regression coverage now removes the released process-lock file before backup, then asserts that the root-created replacement is mode `0600` and owned by the storage directory's service UID/GID. This specifically guards against maintenance scripts stranding the service with a root-owned lock inode.
- Backup/restore now reject existing non-regular lock paths before opening them, so a FIFO cannot block a privileged maintenance process before inode validation. The opened descriptor is still checked for identity, mode and link count.


- Restore installation now records its rollback state before the first directory rename and handles HUP, INT and TERM by attempting to reinstate the original live tree if the staged tree has not been installed. A regression case injects TERM immediately after the original-tree rename and verifies that the database, account state and live payload remain available. This does not make the two-rename swap power-fail atomic: SIGKILL, kernel failure or power loss in the interval can still leave the data root absent, with the original tree retained under its `.pre-restore.*` name; the runbook now documents the recovery procedure. The regression case is added but has not been executed.

| 18 Dec 2026 | Added signal-safe rollback for interrupted restore installation, regression coverage for termination in the rename window, and recovery documentation for uncatchable termination. | `c0495fb9b7a76e22db3a43a06bf7bbe5ee7ebf79`; `4a90c55a2ac68b51a46075300eebd2e9408d6354`; `8b8b1420516eea16a0fcc2754fb25c04ca8bb417`; `add0bee30924a5c6d10ea2e8a72f80359044e71a` |


### Implementation and review additions — 18 December 2026

- Corrected the FUSE writer abort call that prevented the Linux FUSE package from compiling; failed setattr/truncate paths now invoke the node's staged-writer abort method.
- Corrected the FUSE errno precedence so `ENOTEMPTY`, `EISDIR` and `ENOTDIR` are preserved before generic `os.ErrExist` matching. Corrected a CompactFS namespace test to compare the actual stable `Metadata.ID` field rather than a removed `Inode` field.
- Updated Couchbase Lite, CompactFS manager, FUSE, SFTP integration and process-lock test fixtures to use private `0700` storage roots. The tests had been failing on GitHub-hosted Linux because `testing.T.TempDir()` itself is not guaranteed to meet the production storage-root mode contract. The process-lock symlink/hard-link tests now use private parent directories so they exercise the intended lock-path condition rather than failing early on parent permissions.
- Corrected backup/restore descriptor validation to accept both GNU `stat` descriptions for regular files: `regular file` and `regular empty file`. New process-lock files are legitimately empty; the prior string comparison rejected them. Regression coverage now asserts the newly created lock remains empty, single-link, service-owned and mode `0600`.
- Made the restore rollback directory name process-unique with the shell PID suffix. Signal-triggered rollback remains best-effort for HUP/INT/TERM; SIGKILL, kernel failure and power loss remain explicitly documented as uncatchable.
- Added low-cardinality Prometheus metrics for SSH connection counts, authentication successes/failures, SFTP bytes, active staged writers, publication failures and cumulative close latency, storage/database errors, and total/available bytes and inodes for both storage roots. Only fixed `store=account|filesystem` labels are emitted. Added endpoint/exposition and SFTP integration assertions.
- Added `docs/OPERATIONS_TROUBLESHOOTING.md` with lock, disk-full, corruption, backup/restore, interruption, host-key, shutdown and capacity procedures, plus an operator-owned RPO/RTO, encryption and retention policy record. Updated health, testing, packaging, workstream and production go-live documentation.

| 18 Dec 2026 | FUSE compilation/errno and test-fixture corrections; backup lock empty-file handling; restore PID-unique rollback; Prometheus transfer/connection/storage capacity metrics; operational runbook and scope reconciliation. | `1fe3bd01d24ad807f12477f7c99cdace8de71c98`; `b83e5d5d975c9ab2e23270bcbcf29bee2609ee9b`; `4d686cba601bb2ff675d45e31cc8a95c05017014`; `3c70b67e5a0aecd3e51f78befdd7e2710e7b0964`; `4bff1cee7795c0ead6551ab3af6db6fdb8418dbb`; `16b15e954aa42ea50911fb2e44370f9fe77b5b40`; `e3732f4130ddd83b8183c4207a5e0de231effb9a` |


### Debian package lifecycle acceptance extension — 18 December 2026

- Extended `package.yml` beyond clean installation to construct a synthetic higher-version package with an identical payload, exercise dpkg's actual upgrade transition, then remove and reinstall the package.
- The workflow seeds sentinels in the account-store tree, CompactFS tree, host-key path and generated environment configuration; it verifies all survive upgrade, package removal and reinstall, and confirms private storage-root modes are restored.
- This specifically closes the previous evidence gap around Debian package upgrade/removal preservation. The acceptance rerun is tracked separately because the workflow change is newer than the implementation SHA used by the original package pass.
- Workflow update: `705d86194ddf9e6cabb1c624db373eccdec9050b`; run #50256367456.


## Future feature backlog

- [ ] **FUTURE-BACKUP-ROLLBACK:** Optional preceding-release rollback rehearsal and tooling. Deliberately deferred by product-scope decision on 18 December 2026; not a defect, not a current acceptance requirement, and not a production blocker.

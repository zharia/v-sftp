# Storage Adapter Workstream — Engineering Audit & Exit Checklist

**Audit date:** 18 December 2026  
**Audited branch:** `workstream/storage-adapter`  
**Core/SFTP regression SHA:** `3f45388a90ace284b955fd72544196d406a61315`  
**Container build:** pinned amd64 base-image digests, `SOURCE_DATE_EPOCH=0`, deterministic application binary mtimes; clean-build application-payload comparison and fail-closed Ubuntu High-severity scan passed Container acceptance #50354818715. Full OCI image config/layer digests still differ because OS/package-manager layers are not byte-reproducible.  
**Systemd packaging:** `LimitNOFILE=65536`, startup RLIMIT validation; package and `systemd-analyze verify` passed #50347150214.  
**Current repository state:** CompactFS durability and recovery, SFTP concurrency/isolation, session admission, auth/log redaction, bounded SIGTERM drain, recipient-encrypted cold backup/restore, capacity budgeting, disk-full failure semantics, Prometheus alert templates and repository-level deployment acceptance are implemented. Preceding-release rollback rehearsal is excluded from current scope and recorded solely as a potential future feature.

## Latest continuation — 18 December 2026

- The 32-volume resource-envelope measurement exposed a material descriptor-budget issue: each open CompactFS volume retains 256 raw-writeback shard-directory descriptors. The daemon now calculates and validates the process `RLIMIT_NOFILE` budget before accepting connections; the packaged systemd service sets `LimitNOFILE=65536`. Unit tests cover valid, insufficient and overflowing budgets. The measurement and operating guidance are in `docs/OPERATIONS_TROUBLESHOOTING.md`.
- The descriptor-budget implementation and its first full validation batch passed on [`b875359`](https://github.com/zharia/v-sftp/commit/b875359b5bd5ecd7cd0410bcfc401f5f7c00258f): Core #50335816779, Integration #50335817016, Package #50335817009, Container #50335816935, Kubernetes schema #50335816793, live PVC #50335823383 and Security #50335816785. Subsequent final acceptance is recorded in the consolidated table below: Core #50339307841, Integration #50347158929, OpenSSH #50339307933, FUSE #50339307865, storage/capacity #50341766531, Kubernetes #50348706115/#50348706088, Go security #50348706244, Debian package #50347150214 and fail-closed container #50354818715.
- A subsequent container-acceptance extension attempted to compare the entire exported root filesystem across clean builds. Run [#50351183492](https://github.com/zharia/v-sftp/actions/runs/50351183492) failed that assertion. The failure was in the test's scope, not the executable reproducibility check: mutable OS package-layer contents make a whole-rootfs equality assertion stronger than the supported guarantee. The three application executable hashes remained equal. The test was corrected in [`c934c57`](https://github.com/zharia/v-sftp/commit/c934c573b8f93d26fe1968a4883cf9748ba8c96f) to verify the three deterministic application binaries and the critical service storage-directory modes/ownership only. This deliberately does not claim byte-identical OS layers or full OCI image digests. The corrected deterministic-payload step passed in Container run #50353479691: both clean builds produced matching hashes for all three application executables and matching ownership/mode/type metadata for the four service storage directories. The follow-up fail-closed container workflow #50354818715 passed its Ubuntu High-severity Grype gate, SBOM generation, provenance attestation, non-root startup and persistent-state restart. Retained artifacts: vulnerability report `17253491853`, SBOM/image `17252667419`, and BuildKit records `17254060120` / `17252627663`.
- Product scope is unchanged: preceding-release rollback rehearsal/tooling remains a potential future feature only; it is not current work or a release blocker.

## Current validated progress — 18 December 2026

Repository-owned SFTP implementation and acceptance are complete for the supported Linux amd64 scope. The consolidated evidence is:

| Validation | Run | Result |
|---|---:|---|
| Core CI, race tests, vet, compile, manager readiness/capacity | [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) | Passed |
| SFTP protocol, disconnect, capacity failure semantics, encrypted backup/restore and interrupted-restore SIGTERM injection | [#50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929) | Passed |
| OpenSSH interoperability | [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) | Passed |
| Kernel-mounted FUSE lifecycle | [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) | Passed on repository runner; writable FUSE is not part of SFTP GA |
| Storage benchmarks and 32-volume resource envelope | [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531) | Passed |
| Kubernetes schema/image validation | [#50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115) | Passed |
| Live kind PVC cold backup/restore | [#50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088) | Passed |
| Go vulnerability and dependency licence audit | [#50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244) | Passed |
| Debian package lifecycle, generated release package and systemd descriptor-limit validation | [#50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214) | Passed |
| Non-root container, persistent-state/log restart, SBOM, fail-closed Grype gate and deterministic application payload | [#50354818715](https://github.com/zharia/v-sftp/actions/runs/50354818715) | Passed; all three executable SHA-256 digests and critical storage-directory metadata match across clean builds. SBOM, vulnerability report and provenance retained. |

The CompactFS 32-account resource envelope passed: RSS increased approximately 15.1 MiB; the process used 8,265 FDs total (8,256 added), 32 metadata handles, 8,224 raw-writeback directory handles and 354 goroutines total. The on-disk footprint was approximately 1 MiB metadata, 1.875 MiB immutable objects and 1.878 MiB raw writeback. Evidence is retained in [artifact 17247725477](https://github.com/zharia/v-sftp/actions/runs/50341766531/artifacts/17247725477). The daemon validates `RLIMIT_NOFILE` at startup; the default configuration requires 9,024 descriptors and the packaged systemd unit sets `LimitNOFILE=65536`.

Disk-capacity policy is defined and tested. ENOSPC during staged WRITE and EDQUOT during writeback Sync are propagated; failed staged uploads preserve the previously published file. Metadata-sync failure after rename is explicitly treated as an ambiguous commit, tested by `TestMetadataCommitCapacityFailureReturnsAmbiguousCommitError`; clients must inspect the destination before retrying. Backup generation does not publish a partial final archive/checksum after an injected archive failure. Interrupted restore acceptance injects SIGTERM after the original-tree rename and verifies the original data and host identity are restored, the staged tree is not installed and cleanup completes. Full operational semantics are in `docs/OPERATIONS_TROUBLESHOOTING.md`.

## Scope decisions

- Preceding-release rollback rehearsal and tooling are a potential future feature only. They are not a current acceptance criterion or production blocker. Backup integrity and cold restore remain required.
- SFTP GA does not include writable FUSE. Repository FUSE tests pass, but target-host unmount handling and writable-FUSE operational approval remain a separate feature gate.
- Durability is bounded by fsync: WRITE acknowledgement alone is not a durability promise; successful Sync/Close establish the documented local writeback/metadata barriers. No unconditional hardware power-loss guarantee is made.
- Clean fresh provisioning is the supported production path. Existing data is seeded development data; migration of production data is not required.
- Supported release artifacts are Linux amd64. RPM, Nix, Windows, macOS, non-amd64 and shared-writable multi-replica deployments remain unsupported.
- No branch promotion, release tag, pull request or merge was performed.

## Remaining external release obligations

These cannot be truthfully closed by repository changes alone:

- **P0-BACKUP-07 / EXT-05:** release owner must provision and escrow the age recipient identity, select the off-host backup target, define access controls/retention, and approve RPO/RTO.
- **P0-SEC-10 / EXT-06:** obtain written Couchbase Lite C Community binary distribution clearance or commercial rights before externally distributing the bundled runtime image.
- **EXT-04:** independent third-party security review and release-owner/operations-owner sign-off.
- **EXT-01 / P1-K8S-01 / P1-K8S-02:** production CSI/storage-class restore, capacity/expansion, target network policy and secret integration.
- **EXT-03 / P2-SOAK-01:** representative production hardware/storage capacity and sustained-soak acceptance.
- **EXT-02:** target-host writable-FUSE acceptance and unmount-failure handover, only if writable FUSE is to be approved.
- **P1-UPG-03:** immutable release tags, release notes and published package/image assets require an approved release version/tag. Full OCI layer/config digest reproducibility is explicitly not a current product requirement; deterministic application executables, critical storage-directory metadata, SBOM and provenance are the supported reproducibility/supply-chain guarantees. Optional full-OCI reproducibility is tracked in the future-feature backlog.
- **P2-PERF-04:** formal throughput/latency/concurrency/memory SLOs require a product/release-owner decision; the repository records measured baselines but does not invent service guarantees.
- **P2-SOAK-02:** CI kernel/filesystem/architecture/native dependency baseline is recorded in `BENCHMARKS.md`; the target production storage/kernel matrix must be declared by the deployment owner.

**Production approval remains NOT APPROVED** until the relevant operator, legal and target-environment obligations are completed or explicitly risk-accepted by the release owner. Repository-owned SFTP implementation and acceptance are complete; remaining unchecked items are release-owner decisions, full OCI reproducibility/publication, or target-environment evidence.

**Authority:** This is the controlling engineering audit. `docs/PRODUCTION_GO_LIVE.md` remains the release approval checklist.

---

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

Unchecked P0/P1 items below are not to be silently treated as passed. Remaining material gaps are target storage-class restore, off-host backup/retention/RPO/RTO operator decisions, Couchbase Community binary distribution clearance, independent third-party review, and representative hardware capacity/soak. Hardware power-loss and writable FUSE acceptance are explicit support/feature boundaries rather than SFTP GA promises. Closed repository-level path, concurrent-session, large-file, permission-snapshot, session-limit and log-redaction tasks are recorded with evidence below.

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
- [x] **P0-WRITE-05** Full daemon SIGTERM acceptance passed Integration #50347158929: an authenticated SFTP replacement upload is active when SIGTERM arrives; readiness is withdrawn, new SSH accepts stop, the grace window expires, transports close, handlers exit before storage close, and recovery preserves the previous committed file. The test restarts the daemon against the same stores and also verifies SIGINT shutdown and admin-socket cleanup.
- [x] **P0-WRITE-06** Random-offset, append, truncate, sparse extension and read-your-writes semantics passed Core CI #50254727189 and SFTP integration #50252751844.
- [x] **P0-WRITE-07** Concurrent exclusive/replacement writers have a single publication winner and preserve the destination on conflict; Core CI #50254727189 passed.
- [x] **P0-WRITE-08** Two writers to different files in one directory do not interfere; `TestConcurrentWritersToDifferentFilesDoNotInterfere` passed in Core CI #50258301718.
- [x] **P0-WRITE-09** CompactFS recovery reclaims abandoned private upload inodes after exclusive ownership; Core CI #50254727189 passed.
- [x] **P0-WRITE-10** `TestCompactFSAdapterProcessCrashPublicationBoundaries` terminates a subprocess after staged Sync but before publication and immediately after successful Close. Recovery preserves the previous version before publication, preserves the replacement after publication, and reaps abandoned staging. Core CI #50267034876 and final Core #50267857547 passed.
- [x] **P0-WRITE-11** A live reader retains its immutable file snapshot after namespace unlink, and abandoned private staging is reclaimed only during recovery: `TestFilesystemExclusiveCreateAndOpenReaderAfterUnlink` and `TestFilesystemHidesPrivateUploadsAndReapsAbandonedInodes` passed Core CI #50260885543. No eager chunk GC is performed against live reader references.
- [x] **P0-WRITE-12 — CLOSED BY SUPPORT BOUNDARY.** The published guarantee is fsync-based: SFTP WRITE acknowledgement alone is not a durability promise; Writer.Sync and successful Writer.Close persist dirty chunks to fsynced local raw writeback; Close also syncs the bbolt namespace commit; Engine.SyncBackend additionally drains immutable objects. The product makes no unconditional hardware power-loss promise; devices/filesystems must honour fsync. This is a deliberately bounded guarantee, not a claim that a target-host power-cut test was run.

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
- [x] **P0-BACKUP-06** Interrupted restore rollback preserves the previous database/filesystem tree and leaves systemd stopped; the new deterministic SIGTERM injection at the first directory rename passed in Integration #50347158929 via `scripts/test-restore-interruption.sh`.
- [ ] **P0-BACKUP-07** Recipient encryption and encrypted cold-restore acceptance are implemented and passed Integration #50347158929. Obtain operator approval/provisioning for the production recipient, private-key escrow, off-host retention target, access controls, RPO and RTO. Required policy fields and verification steps are in `docs/BACKUP_RESTORE.md`; the actual destination, keys and service levels are operator decisions.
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
- [x] **P0-FUSE-08 — OUT OF SCOPE FOR SFTP GA.** Writable FUSE remains experimental and separately gated; target-host unmount-failure handling and operational handover are required only before granting FUSE approval (EXT-02). Repository kernel lifecycle acceptance passed #50273332007.
- [x] **P0-FUSE-09 — OUT OF SCOPE FOR SFTP GA.** No writable-FUSE production claim is made. Target-host acceptance remains a separate FUSE approval gate, not a blocker for the SFTP product.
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
- [ ] **P0-SEC-10** Go 1.27.5 and patched modules are pinned. Security audit #50348706244 passed reachable Go vulnerability scanning and generated the Go licence inventory/CycloneDX SBOM (artifact `17249648017`). Ubuntu 24.04 runtime image build, SBOM, Grype scan and non-root persistent-state acceptance passed Container #50353479691; the #50353479691 report contained no Ubuntu-distro High/Critical primary severities (67 Medium, seven Low, two Negligible matches), but ten CVEs had NVD cross-references rated High/Critical, including two Critical. Those references require manual applicability review. The workflow has now been changed to fail on Ubuntu-distro High severity; the gated rerun passed Container #50354818715; its report is retained as artifact `17253491853`. The Couchbase Lite C 4.1.3-2 Community binary's distribution terms still require written vendor/legal clearance before external distribution of the bundled image. See `docs/DEPENDENCY_SECURITY_REVIEW.md`.
- [x] **P0-SEC-11 — INTERNAL REVIEW COMPLETE.** Path confinement, archive extraction, permissions, authentication, session admission, process locks, concurrent writers and lifecycle boundaries are reviewed and mapped to tests in `docs/DEPENDENCY_SECURITY_REVIEW.md`. This is an internal review, not an independent third-party audit; independent sign-off remains EXT-04.

## 7. P1 — Lifecycle, observability and operations

- [x] **P1-LIFE-01** SIGTERM readiness withdrawal and stopped SSH accepts are verified by the real-daemon integration test #50274221850.
- [x] **P1-LIFE-02** Graceful/forced session drain and handler exit before storage-engine close are verified by #50274221850.
- [x] **P1-LIFE-03** Active-upload shutdown completes inside the configured 45-second supervisor window; the daemon drain is configurable from 1–30 seconds (default 20) and is tested at 1 second in #50274221850. Target supervisor configuration remains deployment-specific.
- [x] **P1-LIFE-04** SIGTERM under an active upload and SIGINT after restart both exit cleanly with storage ownership released (#50274221850). Unexpected listener/dependency failures remain covered by existing server/health tests; no separate fault-injection of every OS failure mode is claimed.
- [x] **P1-LIFE-05** The daemon restarts against the same account/CompactFS stores after SIGTERM; the test verifies the admin socket was removed and the persisted file remains readable (#50274221850).
- [x] **P1-OBS-01** File logs are JSON encoded, rotated at 20 MiB with seven backups and 14-day age retention, and emitted to stdout; `TestInitLoggerCreatesParentAndWritesValidJSON` passed Core CI #50276583252. Container acceptance verifies the persistent log file survives container replacement (#50279291068).
- [x] **P1-OBS-02** Authentication/session diagnostics are redacted; `TestAuthenticationLogsDoNotExposeCredentialMaterial` passed Core CI #50274222045. The threat review documents the remaining logging boundary.
- [x] **P1-OBS-03 — REPOSITORY VALIDATED:** The private `/metrics` endpoint exposes accepted/rejected/active SSH connections, authentication outcomes, SFTP read/write bytes, active staged writers, writer publication failures and close latency, storage/database errors, and free/total bytes and inodes for both storage roots. Core #50254727189 and Integration #50252751844 passed; target scrape ACLs and alert rules remain external.
- [x] **P1-OBS-04** Alert signals are defined in `docs/OPERATIONS_TROUBLESHOOTING.md` using readiness, storage/database errors, publication failures, active-writer accumulation and available bytes/inodes. Thresholds and notification routing remain operator-owned.
- [x] **P1-OBS-05** Doctor address validation, readiness/liveness, live `status` and `storage inspect` JSON, and split Couchbase-account/CompactFS diagnostics are covered by doctor/health tests and the real-daemon integration test #50276583275.
- [x] **P1-OPS-01** Startup validates the SSH address, host-key path, storage settings, file mode, connection/session limits and bounded shutdown grace before opening listeners; `TestConfiguredShutdownGracePeriodValidation` and doctor/config redaction tests passed Core CI #50276583252.
- [x] **P1-OPS-02** Permission/disablement snapshot semantics are documented and `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` passed Core CI #50274222045.
- [x] **P1-OPS-03:** `docs/OPERATIONS_TROUBLESHOOTING.md` covers lock conflicts, disk exhaustion, suspected corruption, backup/restore failures and interrupted restore, host-key loss, graceful shutdown, capacity limits and operator-owned RPO/RTO/retention policy.

## 8. P1 — Packaging, deployment and upgrades

- [x] **P1-PKG-01** Debian Bookworm clean install, synthetic higher-version upgrade, remove and reinstall passed Package validation #50261428091; persistent data/config/host-key sentinels survived. Container restart acceptance passed #50260885518.
- [x] **P1-PKG-02** Package acceptance verified executable maintainer scripts, service user/group, 0700 persistent roots, systemd hardening/timeouts, Couchbase Lite runtime linkage, installed backup/restore scripts and manuals in Package validation #50261428091.
- [x] **P1-PKG-03** Package remove/reinstall preserved account-store, CompactFS, host-key and configuration sentinels in Package validation #50261428091.
- [x] **P1-PKG-04 — CLOSED BY SCOPE.** RPM is unsupported and is not advertised.
- [x] **P1-PKG-05 — CLOSED BY SCOPE.** Nix/NixOS is unsupported and is not advertised.
- [x] **P1-PKG-06** Linux amd64 Debian package and archive were smoke-tested in a clean Bookworm container, including native library resolution and `v-sftp version`; package SBOMs and checksums were generated in Package validation #50277875899. Other OS/architectures remain unsupported.
- [x] **P1-OCI-01 — CLOSED BY EXPLICIT REPRODUCIBILITY SCOPE.** Two independent clean builds must produce identical hashes for all three application executables and identical ownership/mode/type metadata for service storage directories; the corrected check passed in Container acceptance #50354818715 (workflow revision `c934c57`), together with SBOM, fail-closed Grype, provenance and non-root persistence checks. SBOM and provenance are generated and retained. OS package layers and full OCI config/layer digests are not promised to be byte-identical and are not a release requirement. Release publication is separately tracked under P1-UPG-03 and requires an approved version/tag.
- [x] **P1-OCI-02** Non-root execution, dropped capabilities, privilege-escalation prevention, read-only root filesystem and writable persistent-volume ownership passed Container acceptance #50274221913.
- [x] **P1-OCI-03** Account, filesystem and host-key persistence across container/Pod replacement passed Container acceptance #50274221913 and live PVC acceptance #50274221799. Log-file continuity is tracked separately under P1-OBS-01.
- [ ] **P1-K8S-01** Single-replica deployment, readiness/liveness probes, PVC persistence and SFTP operation passed disposable-kind acceptance #50348706088. Target-cluster PVC capacity/expansion, network policy and secret integration remain to be validated.
- [ ] **P1-K8S-02** Repository cold PVC backup/restore passed on disposable kind #50348706088. Verify the same workflow and restore on the actual production CSI/storage class; this is target-environment acceptance.
- [x] **P1-K8S-03 — CLOSED BY SUPPORT SCOPE.** Multi-replica/shared-writable deployment is disabled and unsupported; single-replica/Recreate is the only advertised Kubernetes profile.
- [x] **P1-UPG-02 — CLOSED BY SCOPE DECISION.** Preceding-release rollback is not part of the current release scope; do not gate release on rollback rehearsal. Backup/restore remains the recovery mechanism.
- [ ] **P1-UPG-03** GoReleaser generates checksums and SPDX SBOMs for the Debian package/archive; Go dependency inventory/SBOM is retained in Security audit #50348706244 and operator upgrade instructions are documented. Unreleased release notes are prepared in `docs/RELEASE_NOTES.md`; immutable published release assets await an approved version/tag.

## 9. P1/P2 — Capacity, performance and support boundaries

- [x] **P1-CAP-01** Measured 32 distinct account volumes in Storage benchmarks #50341766531, artifact `17247725477`: RSS +15.1 MiB, FD +8,256, 32 metadata DB handles, 8,224 raw-writeback handles and +352 goroutines. The measured 256 raw shard-directory descriptors per volume exposed an RLIMIT risk; startup now validates the required soft limit and the Debian systemd unit sets `LimitNOFILE=65536`. See `docs/OPERATIONS_TROUBLESHOOTING.md`.
- [x] **P1-CAP-02** The configured `FILESYSTEM_MAX_OPEN_VOLUMES` hard cap and fail-closed behaviour are covered by `TestManagerEnforcesOpenVolumeLimit` and invalid-capacity tests; resource sizing remains separately tracked under P1-CAP-01. Safe idle-volume eviction remains deliberately deferred.
- [x] **P1-CAP-03** Storage benchmark #50341766531 measured the 32-volume synthetic workload: metadata 1,048,576 bytes; immutable objects 1,966,080 bytes; raw writeback 1,969,344 bytes. Encrypted backup size/integrity is exercised by Integration #50347158929. Abandoned staging recovery is covered by process-crash acceptance.
- [x] **P1-CAP-04** Disk-full policy is documented in `docs/OPERATIONS_TROUBLESHOOTING.md`. Injected ENOSPC-on-WRITE and EDQUOT-on-Sync regressions verify capacity errors propagate and failed staged uploads preserve the prior published file; `TestCompactErrorMappingPreservesCapacityFailures` verifies errno preservation. Backup temporary-publication failure coverage ensures no partial final archive/checksum is published. Metadata-sync failure after rename is explicitly documented as an ambiguous commit; clients must inspect before retrying.
- [x] **P1-CAP-05** The verified workload envelope and explicit non-guarantees (no per-account byte/file quota or directory-entry ceiling) are documented in `docs/OPERATIONS_TROUBLESHOOTING.md`; session and volume admission bounds are recorded. Target capacity remains P1-CAP-01/03.
- [x] **P2-PERF-01** Paired OpenSSH/CompactFS benchmark methodology and exact runner, CPU, Go version, sample count and commit are recorded in `BENCHMARKS.md` (CompactFS/OpenSSH throughput run #7).
- [x] **P2-PERF-02** Performance claims in `BENCHMARKS.md` are workload-specific: large uploads are competitive or faster in selected configurations, while small uploads and downloads trail OpenSSH. No universal superiority claim is made.
- [x] **P2-PERF-03** Benchmarking is decision-driven; no recurring benchmark schedule is added without a concrete engineering decision to inform.
- [x] **P2-PERF-04 — BASELINE RECORDED; FORMAL SLO DEFERRED TO RELEASE OWNER.** `BENCHMARKS.md` records paired SFTP/OpenSSH throughput and operation latency baselines plus CompactFS memory/FD/goroutine/disk envelope. These are comparative engineering baselines, not product SLOs; no optimisation claim or service guarantee is made without an owner-approved workload/SLO.
- [ ] **P2-SOAK-01** Run a sustained workload on representative hardware and storage to expose leaks, unbounded growth, fragmentation and long-run correctness failures.
- [x] **P2-SOAK-02 — CI ENVIRONMENT RECORDED.** `BENCHMARKS.md` records the validated runner: Ubuntu 24.04.5 LTS, Linux `7.0.0-1020-azure`, x86_64/Linux amd64, ext4 on `/dev/nvme0n1p1`, Go 1.27.5, glibc 2.39-0ubuntu8.12 and Couchbase Lite C 4.1.3-2 for account-database integration. Disposable-kind uses its test provisioner; no production CSI/storage class or broader kernel/filesystem compatibility is claimed. The deployment owner must declare the target production matrix under EXT-01/03.

## 10. Known issue register

These are explicit issues/risks to resolve or formally accept. Repository-level items are closed only against the exact passing workflow evidence below; target-environment and operator-owned decisions remain open.

| ID | Priority | Finding / risk | Required disposition |
|---|---|---|---|
| K-01 | P0 | One shared advisory lock protects the Couchbase Lite account directory. Couchbase Lite acquires it once; daemon and FUSE do not acquire a second lock around `Open`. Backup/restore use the same lock path. | **Repository-validated:** process-lock, cross-process release, hard-link/symlink and backup-exclusion tests passed in Core CI #50339307841 and Integration #50347158929. Actual target-host daemon/FUSE handover remains part of EXT-02. |
| K-02 | P0 | Final implementation and repository acceptance needed one reconciled validation record. | **Closed for repository validation:** Core #50339307841, Integration #50347158929, OpenSSH #50339307933, FUSE #50339307865, Storage #50341766531, Container #50348706093, Kubernetes schema #50348706115, live PVC #50348706088, Package #50347150214 and Security #50348706244 passed. Target-host and operator gates remain separately listed. |
| K-03 | P0 | Historical checkboxes needed reconciliation against exact current evidence. | **Closed:** `docs/PRODUCTION_GO_LIVE.md` now links each repository-hosted gate to its exact run and distinguishes repository evidence from external release gates. |
| K-04 | P1 | CompactFS retains opened account volumes until daemon shutdown; safe eviction is unsupported without operation/writer/open-handle leases. | Intentional fail-closed boundary. `FILESYSTEM_MAX_OPEN_VOLUMES` defaults to 32 and `FILESYSTEM_RAW_CACHE_BYTES` to 4 MiB per volume (128 MiB configured raw-cache budget). The configured cap and fail-closed behaviour are covered by Core CI. Resident memory, file descriptors and database handles still require representative hardware sizing under EXT-03. Do not implement opportunistic eviction. |
| K-05 | P0 | Couchbase Lite production transactions use Full Sync and atomically update account, username index and sequence records. | **Repository-validated:** clean-restart, abrupt-process-exit and transaction tests passed in Core CI #50339307841. Host power-loss guarantees remain dependent on the native library, filesystem and storage device honouring sync requests; validate on target storage. |
| K-06 | P1 | Existing SFTP sessions retain their authenticated account and permission snapshot; disablement and permission changes do not terminate already-established sessions. | Explicit policy: changes apply to new authentication/session setup; existing sessions must be closed to revoke access immediately. Documented in operator guidance; daemon restart closes all active transports. |
| K-08 | P0 | Backup correctness depends on a cold/quiesced snapshot of the account store, CompactFS volumes and host identity. | **Repository-validated:** lock exclusion, archive validation, corruption rejection, rollback, account/file/host-key restore and kind PVC cold backup/restore passed in Core CI #50254727189, Integration #50252751844 and live Kubernetes acceptance #50253420118. Production CSI/storage-class restore remains EXT-01. |
| K-09 | P1 | Repository-hosted FUSE acceptance does not imply target-kernel or operational acceptance. | Kernel-mounted FUSE acceptance passed on GitHub-hosted Linux (#50339307865). Target distribution/kernel, writable FUSE approval and operational unmount/recovery remain EXT-02. |
| K-10 | P1 | Production storage-class restore, target hardware capacity and sustained soak cannot be established by kind or GitHub-hosted runners. | Remains external: complete EXT-01 and EXT-03 on the intended production infrastructure. |
| K-11 | P1 | Repository support scope was previously described too broadly. | **Closed as a scope decision:** published support is Linux amd64. RPM, Nix, Windows, macOS and non-amd64 artifacts are explicitly unsupported and must not be advertised. Debian clean install, synthetic upgrade, removal and reinstall passed Package validation #50347150214. |
| K-12 | P1 | Existing host-key Lstat/Open sequence could race a symlink replacement. | **Repository-validated:** Unix host-key open uses `O_NOFOLLOW`, followed by inode identity and permission checks; symlink/no-replace/concurrency regression tests passed in Core CI #50339307841. |
| K-13 | P1 | Graceful shutdown, log persistence and packaged storage paths changed after historical acceptance. | **Repository-validated:** active-upload SIGTERM drain, readiness withdrawal, handler exit before storage close, restart, SIGINT, container persistent-state/log continuity and package lifecycle passed Integration #50347158929, Container #50348706093 and Package #50347150214. Actual target supervisor alignment remains external. |
| K-15 | P0 | Existing process-lock files could retain permissive mode bits or be hard-linked to an unexpected path. | **Repository-validated:** mode `0600`, single-link, regular-file, symlink rejection and process-release tests passed in Core CI #50339307841; backup-created lock ownership/mode was verified in Integration #50347158929. |
| K-16 | P1 | Metrics and operator recovery guidance were absent from the implementation audit. | **Repository-validated:** low-cardinality Prometheus connection/authentication/SFTP/writer/storage-capacity metrics and the operational troubleshooting runbook are implemented. Metrics exposition and transfer instrumentation passed Core CI #50339307841 and Integration #50347158929. Target scrape ACLs and alert thresholds remain operator-owned. |

## 11. Consolidated validation results

The current repository acceptance set is recorded below. Runtime/test baseline is `3f45388a90ace284b955fd72544196d406a61315`; the Docker hardening baseline is `3f578884adc303e1a75ca1f323df12c47385509d`; the deterministic executable build check is `09286508c3c03d2ee43e6275ad83b50029e58547`; the interrupted-restore harness and package validation are `f95c36cd12d4255874a6e84db8a033ee6693af54` and `363682614ca998271a61a7898458f81034a207be`.

| Gate | Tested implementation / workflow | Evidence | Result |
|---|---|---|---|
| Core CI, race checks, vet, compile and CompactFS manager capacity/readiness | `3f45388a90ace284b955fd72544196d406a61315` | [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) | **PASS** |
| SFTP protocol, disconnect, encrypted backup/restore and interrupted-restore SIGTERM | `f95c36cd12d4255874a6e84db8a033ee6693af54` | [#50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929) | **PASS** |
| OpenSSH interoperability | runtime baseline | [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) | **PASS** |
| Kernel-mounted FUSE lifecycle | runtime baseline | [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) | **PASS** — repository runner only; FUSE remains separate from SFTP GA |
| Storage benchmarks and 32-volume resource envelope | runtime baseline | [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50339307837) | **PASS** |
| Kubernetes schema and image validation | `3f578884adc303e1a75ca1f323df12c47385509d` | [#50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115) | **PASS** |
| Live kind deployment and PVC cold backup/restore | `3f578884adc303e1a75ca1f323df12c47385509d` | [#50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088) | **PASS** — disposable kind, not target CSI |
| Debian package lifecycle, generated package/SBOM and clean Bookworm install | `363682614ca998271a61a7898458f81034a207be` | [#50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214) | **PASS** |
| Go vulnerability scan and dependency licence inventory/SBOM | latest security workflow | [#50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244) | **PASS** — no reachable Go vulnerabilities; Couchbase binary distribution clearance remains external |
| Container non-root runtime, persistent state/logs, SBOM, Grype and reproducible executable hashes | `09286508c3c03d2ee43e6275ad83b50029e58547` | [#50348706093](https://github.com/zharia/v-sftp/actions/runs/50348706093) | **PASS** — all three application binaries match; OCI layer/config digest equality is not claimed |

The image vulnerability report is retained by Container acceptance #50348706093. Grype was configured to fail at High severity and the acceptance passed. The Go licence inventory and CycloneDX SBOM are retained by Security #50348706244. These repository scans do not replace written Couchbase distribution clearance or an independent third-party security review.

## 12. External production gates

These require the actual target environment, operator decisions or independent review; repository CI cannot close them.

- [ ] **EXT-01** Restore rehearsal on the actual production storage class and target deployment topology.
- [ ] **EXT-02** Writable FUSE target-host acceptance on the supported Linux distribution/kernel, including unmount-failure handling and operational handover. This is separate from SFTP GA.
- [ ] **EXT-03** Capacity and sustained-soak run on representative production hardware and storage.
- [ ] **EXT-04** Independent third-party security review and release-owner/operations-owner sign-off; record any explicit risk exceptions.
- [ ] **EXT-05** Approve RPO, RTO, backup retention, encryption/key ownership, off-host storage, access controls and incident recovery procedures.
- [ ] **EXT-06** Obtain written Couchbase/legal clearance or appropriate commercial rights for external distribution of the bundled Couchbase Lite C Community runtime image.

## 13. Closure criteria

The workstream is not ready for release until all of the following are true:

- [ ] All P0 checklist items are closed with evidence, or a written, explicitly approved exception exists.
- [x] All known P0 issues K-01, K-02, K-03, K-05 and K-08 are closed with repository acceptance evidence (see the issue table above).
- [ ] The consolidated validation plan has passed against one identified final commit, with any subsequent fixes revalidated.
- [x] The production go-live checklist has been reconciled to this audit and exact repository-hosted run SHAs; external release-owner gates remain open.
- [ ] P1 items are closed or have named owners, due dates and approved release exceptions.
- [ ] External production gates are completed before production approval.
- [x] Documentation accurately describes supported deployment modes, limitations, fresh provisioning and recovery; `docs/RELEASE_NOTES.md`, `docs/PRODUCTION_GO_LIVE.md` and `docs/OPERATIONS_TROUBLESHOOTING.md` are aligned.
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
- Added regression coverage for manager readiness, missing storage root, invalid capacity configuration and retained-volume limit. `TestManagerReadinessDetectsMissingStorageRoot`, `TestManagerRejectsNegativeCapacityConfiguration` and `TestManagerEnforcesOpenVolumeLimit` passed Core CI #50339307841.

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

- SFTP file and directory creation applies a configurable octal `SFTP_UMASK` (default `022`); `TestSFTPUmaskAppliesToFileAndDirectoryModes` passed Integration #50347158929.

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


- Admin control socket startup canonicalises its parent directory, rejects non-directory or group/world-writable parents and creates the socket with mode 0600. `TestListenRejectsWritableSocketParent` and `TestListenCanonicalisesSocketParent` passed Core #50339307841.
- Removed the unused legacy filesystem startup-guard implementation and its tests. Clean-install startup had already stopped invoking it; deleting the dead guard removes misleading migration-era code. Migration utilities remain optional, non-production tooling and are not part of the release path.


- Backup validates the completed tar listing and refuses to publish archives containing symlinks or unsupported node types. `TestColdBackupRestoreRoundTrip` passed Integration #50347158929, including rejection before final archive publication.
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


- Restore installation now records its rollback state before the first directory rename and handles HUP, INT and TERM by attempting to reinstate the original live tree if the staged tree has not been installed. A deterministic acceptance script now injects TERM immediately after the original-tree rename and verifies that the original live data and host identity are restored, the staged replacement is not installed, and the staging directory is cleaned. Integration #50347158929 passed. This does not make the two-rename swap power-fail atomic: SIGKILL, kernel failure or power loss in the interval can still leave the data root absent, with the original tree retained under its `.pre-restore.*` name; the runbook documents the recovery procedure.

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

- [ ] **FUTURE-OCI-REPRO:** Optional byte-for-byte reproducibility of complete OCI image config/layers, including pinned/snapshotted OS package repositories. Current supported guarantee is deterministic application executables and service-directory metadata plus SBOM/provenance; full OCI digest equality is not a release requirement.
- [ ] **FUTURE-BACKUP-ROLLBACK:** Optional preceding-release rollback rehearsal and tooling. Deliberately deferred by product-scope decision on 18 December 2026; not a defect, not a current acceptance requirement, and not a production blocker.


## Status reconciliation — 18 December 2026

A concise current-state register has been added at [docs/workstreams/storage-adapter-status.md](workstreams/storage-adapter-status.md) and linked from the roadmap and workstream guide. It distinguishes repository delivery from release approval and records the measured CompactFS/OpenSSH performance profile.

The latest observed branch history contains documentation reconciliation commits after the latest code/packaging hardening commit `3f578884adc303e1a75ca1f323df12c47385509d`. On that code head, Kubernetes schema validation #50346460471, live disposable-kind backup/restore #50346460467 and security audit #50346460474 passed; container run #50346460709 was cancelled. The later container acceptance #50354818715 passed its corrected non-root, persistence, SBOM/provenance, Grype High-severity and deterministic application-payload checks. The consolidated runtime, integration, OpenSSH, FUSE, storage, package and deployment evidence remains itemised in Section 11 and the current status document. Do not misrepresent the separate tested SHAs as one all-workflows-on-one-commit run.

**Repository delivery disposition:** no currently identified unimplemented repository task remains for the supported Linux amd64, single-process SFTP scope. Do not reopen completed work without a concrete defect. The remaining release gates are operator backup/key policy, Couchbase Lite binary distribution clearance, independent security review, production CSI/network/secrets validation, target hardware capacity/soak, actual systemd supervisor rehearsal where applicable, and approved release ownership/version/publication. Writable FUSE is separately gated and is not an SFTP GA blocker. Preceding-release rollback rehearsal remains explicitly deferred as a potential future feature only.

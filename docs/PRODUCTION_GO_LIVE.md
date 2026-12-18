# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** Repository implementation and acceptance are complete for the supported Linux amd64 SFTP scope. Core #50339307841, SFTP/backup/restore integration #50347158929, OpenSSH #50339307933, kernel FUSE #50339307865, storage capacity #50341766531, Kubernetes schema #50348706115, live kind PVC restore #50348706088, security/licence scan #50348706244, package lifecycle #50347150214 and corrected container acceptance #50354818715 passed. The container run verified non-root persistent-state/log restart, deterministic application executables and service-directory metadata, SBOM/provenance and Grype scanning. The report has Ubuntu-distro severities below High, but includes NVD High/Critical cross-references requiring manual triage; a fail-closed Ubuntu High-severity gate passed in Container #50354818715. NVD High/Critical cross-references remain explicitly documented for manual applicability review. Full OCI layer/config digest equality is not claimed. Target-host, operator and legal release gates remain open. A checkbox is complete only when implementation, regression/acceptance evidence and passing CI exist for the exact code being promoted.

## Release decision

- [ ] Release and operational owners identified.
- [x] Preceding-release rollback rehearsal explicitly excluded from current release scope; optional future feature only.
- [x] Supported deployment profile documented: Linux, one v-sftp process, Couchbase Lite account database plus CompactFS account volumes on one persistent data volume.
- [ ] Every P0 gate below closed with reproducible evidence. Operator backup policy and Couchbase binary distribution clearance remain outstanding; production approval is therefore withheld.
- [ ] Applicable P1 gates closed or an explicit exception approved.
- [x] Fresh install, account provisioning, encrypted cold backup/decryption/restore, deterministic SIGTERM interrupted-restore preservation, and disposable-kind PVC cold backup/restore passed in Integration #50347158929 and Kubernetes live acceptance #50348706088. Production-target CSI/backup policy rehearsal remains external.
- [x] Go dependency vulnerability scan, Go licence inventory and CycloneDX module SBOM generated; container SBOM, Grype scan and provenance attestation generated in CI. Couchbase Community binary distribution clearance remains a separate legal gate.
- [x] Draft release notes prepared in `docs/RELEASE_NOTES.md`; operator upgrade instructions are documented.
- [ ] Approved semantic version/tag selected and immutable package/image assets, checksums, SBOM and provenance published.
- [ ] Go-live approval recorded.

## External release-owner gates

These obligations are deliberately not marked complete by repository CI:

- [ ] Written Couchbase Lite C Community binary distribution clearance or commercial rights for the bundled runtime image.
- [ ] Independent third-party security review and recorded release-owner/operations-owner risk acceptance.
- [ ] Provisioned/escrowed age identity, off-host backup destination, retention/access policy and approved RPO/RTO.
- [ ] Production CSI/storage-class restore, target network policy/secret integration and representative hardware capacity/soak acceptance.
- [ ] Target-host systemd lifecycle/failure-restart rehearsal. The unit syntax, descriptor budget and daemon signal handling are repository-tested.
- [ ] Release and operational owners, approved version/tag, release notes and final go-live approval recorded.

## P0 — Filesystem integrity and confinement

- [x] All virtual paths are confined to the authenticated account root. Traversal, absolute-path tricks, malformed names and cross-account access are rejected; Core CI #50339307841 passed adversarial path and account-isolation tests.
- [x] Namespace mutations are atomic: exclusive create, mkdir, rename, unlink and rmdir; successful namespace operations synchronise metadata before acknowledgement. Core CI #50339307841 passed.
- [x] Stable node identity survives rename; Core CI #50339307841 passed.
- [x] Open readers retain a stable document/blob snapshot across replacement and unlink; Core CI #50339307841 passed.
- [x] Random-offset writes, append, sparse extension, truncate and read-your-writes behave consistently; Core CI #50339307841 and Integration #50347158929 passed.
- [x] Sparse files use chunk-indexed references; logical holes do not allocate dense chunk-reference arrays; Core CI #50339307841 passed.
- [x] Unsupported UID/GID ownership changes fail explicitly; kernel FUSE acceptance #50339307865 passed.
- [x] Tests cover adversarial paths, Unicode names, large logical sparse files, concurrent directory operations and account isolation; Core #50339307841 and Integration #50347158929 passed.
- [x] POSIX filename handling is consistent across SFTP and FUSE, including backslash as a valid Linux filename character; Core #50339307841 and FUSE #50339307865 passed.
- [x] SFTP rename requires both delete and write permission; mkdir honours the requested mode and applies the configured SFTP umask; Integration #50347158929 passed.
- [x] FUSE create/open flags preserve existing data unless O_TRUNC is set, failed release/setattr aborts staged writes, and ownership matches the mounting service identity; FUSE #50339307865 passed.
- [x] No filesystem payload bytes or host root paths are stored in account documents or ordinary payload files; Core CI #50339307841 passed.

## P0 — Staged writes, durability and recovery

- [x] Successful close atomically publishes complete file content and metadata; Close synchronises the namespace commit before success is returned. Core CI #50339307841 passed.
- [x] Sync persists recoverable staged state without publishing it; the previous version remains visible until Close publishes the replacement. Core CI #50339307841 passed.
- [x] Abort never publishes; Core CI #50339307841 passed.
- [x] Failed close, process crash or disconnect never exposes a partial replacement. Subprocess crash tests terminate after Sync/before publication and after Close/after publication; Integration #50347158929 and Core #50339307841 passed.
- [x] CompactFS recovery, after acquiring exclusive volume ownership, reclaims abandoned private staging inodes without changing the last published namespace; Core CI #50339307841 passed.
- [x] In-process writer reservations and publication conflicts prevent two active writers from silently overwriting one another; Core CI #50339307841 and Integration #50347158929 passed.
- [x] Tests cover failed close, explicit abort, disconnect, process restart and replacement of an existing file; Core #50339307841 and Integration #50347158929 passed.
- [x] Cross-process volume ownership is rejected before a second daemon, FUSE mount or backup process can open the same account volume; shared-lock contention and process-exit release tests passed Core #50339307841.
- [x] Durability contract is explicitly bounded: SFTP WRITE acknowledgement alone is not a durability promise; Writer.Sync and successful Writer.Close persist dirty chunks to fsynced local raw writeback; Close also synchronises the bbolt namespace commit; Engine.SyncBackend additionally drains immutable objects. The product makes no unconditional hardware power-loss promise; the filesystem/device must honour fsync. This is a support boundary, not a claim that a target-host power-cut test was performed.

## P0 — Native dependency and persistence

- [x] Couchbase Lite C version is pinned and installed by CI/package build for the account store; CompactFS is pinned in go.mod for SFTP and Linux FUSE filesystem storage.
- [x] Release binaries are built with CGo enabled and linked against the supported native library.
- [x] Runtime library availability is verified in the Ubuntu 24.04 Noble container runtime and Linux package acceptance; package metadata provisions the native library.
- [x] The Couchbase Lite account database and the complete CompactFS account-volume tree are persisted together.
- [x] Account documents, username indexes and the account-ID sequence share the Couchbase Lite account database; CompactFS metadata, immutable objects and raw writeback are included in cold backup/restore.
- [x] No SQL runtime backend, filesystem backend selector or host-directory fallback remains in the live data path; the legacy filesystem migration is outside the supported production path.
- [x] Couchbase Lite account/authentication transactions use Full Sync and atomically commit account, username index and ID sequence changes; clean-restart and abrupt-process-exit recovery checks passed in Core CI #50252751649 on the final implementation SHA.
- [x] Backup/restore preserves the Couchbase Lite account database, all CompactFS account volumes and the SSH host key as one cold data-directory snapshot.
- [x] Restore is tested together with account documents and SSH host identity.
- [x] Backup fails closed on missing CompactFS roots, symlinked roots, unsafe archive parents, unsupported symlink entries and injected archive-read failure; `TestColdBackupRestoreRoundTrip` passed Core #50339307841 and Integration #50347158929.

## P0 — SFTP protocol and FUSE acceptance

- [x] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps; End-to-end #50339307933 passed.
- [x] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths, 16 MiB files, 300 small files, deep paths and sparse logical files; Integration #50347158929 passed.
- [x] A second independent SFTP client is tested: OpenSSH client acceptance #50339307933 passed against the CompactFS-backed service.
- [x] SFTP and standalone Linux FUSE use the same CompactFS account-volume layout; Couchbase Lite is account storage only.
- [x] The shared process lock enforces exclusive ownership across independent processes; Core CI #50254727189 passed the cross-process contention test. Daemon and standalone FUSE both open the same Couchbase Lite engine lock. Target-host handover remains part of separate FUSE approval.
- [x] FUSE tests cover create, read, write, flush/fsync, release, random-offset replacement, dentry invalidation after atomic publication, rename, unlink, truncate, sparse reads and restart/remount recovery against CompactFS.
- [x] FUSE ownership presentation and unsupported operations are documented.
- [x] FUSE is explicitly excluded from SFTP GA. Writable FUSE remains experimental and unapproved until its separate target-host mount, unmount-failure and operational-handover gates are satisfied; this is not an SFTP production blocker.

## P0 — SSH identity and authentication

- [x] Host keys are created atomically, opened without following symlinks, are regular files and have restrictive permissions; account and filesystem roots reject broad directory permissions. Core CI #50339307841 passed the corresponding regression suite.
- [x] The local admin control socket is created beneath a canonical, non-group/world-writable directory and has mode 0600; active sockets cannot be replaced and stale sockets are reclaimed only after inode revalidation. Core CI #50339307841 passed parent, socket lifecycle, protocol-bound and peer-credential regression tests.
- [x] Existing host identity survived container/Pod replacement, cold restore and Debian upgrade/removal/reinstall sentinel acceptance; Container #50354818715, Kubernetes live #50348706088 and Package #50347150214 passed.
- [x] Host-key backup, restore, replacement and rotation are documented and tested; Core #50339307841 and live PVC restore #50348706088 passed.
- [x] Password and public-key authentication cover valid, invalid, disabled and malformed credentials.
- [x] Authentication failures do not reveal whether a username exists or which credential check failed; auth callback regression tests passed Core #50339307841.
- [x] Global connection admission (256), per-source/account authentication rate limits and per-account authenticated session cap (default 8) are implemented and tested; Core #50339307841 passed.
- [x] Passwords, private keys, credentials, connection strings and file contents are not emitted by authentication/session diagnostics; log-redaction regression passed Core #50339307841.
- [x] Permission changes and disablement apply to new session snapshots; existing sessions retain the authentication-time snapshot and require termination for immediate revocation. `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` passed Core #50339307841.
- [x] Permission changes and disablement apply to new session snapshots; existing sessions retain the authentication-time snapshot and require termination for immediate revocation. `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` passed Core #50339307841.

## P0 — Deployment

- [x] OCI base images are digest-pinned; SBOM/provenance are generated; all three Linux amd64 application executables reproduce byte-for-byte across independent clean builds (Container #50354818715). Full OCI layer/config byte reproducibility is not claimed.
- [ ] Publish the image under an approved immutable version tag; release publication awaits release-owner version approval.
- [x] Container image, Debian post-install/upgrade and Kubernetes PVC initialisation provision Couchbase Lite and CompactFS roots with mode `0700`; container and disposable-kind acceptance runs start the application as UID/GID 10001. Container #50354818715 and package #50347150214 pass; Kubernetes schema validation #50348706115 passes.
- [x] Runtime image runs non-root, drops capabilities, prevents privilege escalation and uses a read-only root filesystem.
- [x] Couchbase Lite account state, CompactFS account volumes and host key persist across container/Pod replacement.
- [x] Container acceptance #50348706093 verifies the persistent log file remains readable after restart against the same data volume.
- [x] Real-daemon SIGTERM acceptance passed Integration #50347158929: readiness withdrawal, stopped SSH accepts, active-upload forced transport close, handler exit before storage-engine close, preservation of the prior committed file, clean restart and SIGINT shutdown. The configurable drain is 1–30 seconds (default 20); systemd/Kubernetes supervisor grace is 45 seconds.
- [x] Startup, liveness and readiness probes are tested against dependency failures.
- [x] The single-replica PVC profile, persistent data-root layout and disposable-kind cold restore are documented and validated (#50348706115; live restore #50348706088 passed). Production CSI/access-mode/capacity/expansion acceptance remains external.
- [ ] Network exposure restricts SFTP and database traffic; health/metrics endpoints are not public. The deployment owner must apply cluster-specific NetworkPolicy/ingress ACLs; repository manifests do not invent a client source CIDR.
- [x] Kubernetes manifests pass schema validation and a disposable kind-cluster live deploy, non-root startup, SFTP transfer and cold PVC backup/restore rehearsal (#50348706115 and #50348706088). Target-cluster CSI and upgrade acceptance remain external.
- [x] Single-process/single-replica deployment remains the supported profile; the manifest uses one replica and a Recreate strategy. Shared multi-replica storage remains unsupported.
- [x] Exclusive ownership between the SFTP daemon, standalone FUSE mount and backup/restore is enforced by the shared process lock; cross-process contention and abrupt-exit release tests passed Core #50339307841.

## P1 — Operations and recoverability

- [x] Startup validates required environment values, CompactFS volume/cache limits and the calculated `RLIMIT_NOFILE` budget before binding listeners; `resource_limits_test.go` covers the descriptor budget and fail-closed errors. Core CI #50335816779 passed.
- [ ] Actual PID-1-managed systemd start/stop/restart/failure-restart acceptance remains target-host validation. Static unit syntax and `LimitNOFILE=65536` are checked by package validation; daemon SIGTERM/SIGINT drain and restart behaviour pass SFTP integration #50347158929.
- [x] Liveness and readiness distinguish process health from database/storage readiness.
- [x] Zap structured logging is used; authentication/session log-redaction regression tests verify usernames, passwords and key markers are absent. Core CI #50339307841 passed.
- [x] **IMPLEMENTED — REPOSITORY VALIDATED:** The private `/metrics` endpoint exports aggregate SSH connection, authentication, SFTP byte, active-writer, writer-publication latency/failure, storage-error, account-database-error and storage bytes/inode capacity metrics without user-controlled labels. Core CI #50339307841 and SFTP integration #50347158929 passed. Target scrape ACLs and alert thresholds remain operator gates.
- [x] Prometheus alert templates in `deploy/monitoring/v-sftp-alerts.yaml` cover target unavailability, database/storage errors, publication failures, free-byte/inode exhaustion and sustained staged-writer pressure. Active-writer pressure is a proxy, not an exact staging-byte growth metric; thresholds require deployment tuning.
- [x] Non-secret effective settings are available in `/etc/v-sftp/v-sftp.env` and the installed systemd unit; Kubernetes non-secret settings are in the ConfigMap. Secret values are not exposed through `/metrics` or health endpoints. No secret-dumping diagnostic command is provided.
- [x] Recipient-based age encryption is implemented in the cold-backup utility; mandatory mode fails closed without a recipient. Integration #50347158929 exercises encryption, encrypted checksum verification, decryption, full restore, missing-recipient rejection and interrupted-restore data preservation.
- [ ] Release owner provisions/escrows the age identity, off-host backup target, retention/access controls, and approves RPO/RTO. A local encrypted archive alone is not an off-host backup.
- [x] Restore is tested into a clean environment, including users, permissions, filesystem metadata, blobs and host identity.

## P1 — Packaging and upgrades

- [x] Debian clean install, synthetic higher-version upgrade, removal and reinstall are tested; Package validation #50347150214 passed.
- [x] RPM is explicitly unsupported and is not advertised.
- [x] Nix package and NixOS module are explicitly unsupported and are not advertised.
- [x] The supported release claim is Linux amd64 only; GoReleaser package/archive validation passed in #50347150214. No other OS or architecture is claimed.
- [x] Package ownership, permissions, service hardening, runtime library resolution and directory creation are verified; Package validation #50347150214 passed.
- [x] Uninstall preserves user data, configuration, databases and host keys unless explicit purge is requested; package lifecycle sentinel acceptance #50347150214 passed.
- [x] Fresh installation and clean account provisioning passed container #50348706093, package #50347150214 and disposable-kind #50348706115 acceptance. Preceding-release rollback remains a potential future feature only.

## P2 — Performance and capacity

- [ ] Formal throughput/latency/concurrency/memory/database-growth SLOs require release-owner approval. Measured loopback and 32-volume resource baselines are recorded in `BENCHMARKS.md`; these are not promoted to service guarantees.
- [x] BENCHMARKS.md records small/large SFTP transfers, sequential and random-offset writes, sparse-file behaviour, concurrent clients and the 32-volume resource envelope. Sustained production soak remains external under P2-SOAK-01.
- [x] Chunk/writeback changes are retained only with paired benchmark or allocation evidence; the unpaired 16 MiB staging-pool experiment was reverted and documented in `BENCHMARKS.md`.
- [x] `docs/OPERATIONS_TROUBLESHOOTING.md` records storage-root bytes/inodes monitoring, 32-volume memory/FD/disk envelope, raw-cache sizing and ENOSPC/EDQUOT handling. No per-account byte/file quota is claimed.
- [x] Repository-runner 32-volume capacity envelope passed in Storage backend benchmarks #50341766531 (artifact `17244840992`). The daemon validates RLIMIT_NOFILE against the configured volume budget; packaged systemd sets `LimitNOFILE=65536`. Target-hardware sustained soak remains an external capacity gate.
- [ ] Sustained soak on representative production hardware/storage remains external acceptance (EXT-03); repository CI capacity envelope is not a soak test.

## Proposed supported deployment matrix

This is a target matrix, not a claim that production acceptance has passed.

| Deployment mode | Intended status | Required gate |
|---|---|---|
| Linux amd64, one process, Couchbase Lite accounts + CompactFS filesystem volumes | Initial GA candidate; not production-approved | Final storage/SFTP/recovery/backup acceptance and operational sign-off |
| Multiple server processes / replicas sharing storage | Unsupported / deferred | Cross-process database, volume-lease and host-key coordination proof |
| Writable Linux FUSE | Repository-functional-qualified; production enablement separately gated | Kernel-mounted write-path acceptance in CI, plus target-host kernel/helper/service-account and mount-policy rehearsal |
| OCI container, single replica | Repository-tested deployment target | Target registry, storage, network, secrets and restore acceptance |
| Kubernetes, single replica | Repository-tested on disposable kind only | Target cluster CSI/storage-class, ingress, network policy and restore rehearsal |
| Debian package | Linux amd64 candidate | Clean-host install/upgrade/removal and final-SHA package validation |
| Linux archive | Not advertised / unsupported | Use the Debian Linux amd64 package for the initial supported deployment |
| RPM, Nix, Windows, macOS, non-amd64 | Unsupported | Do not advertise or deploy |

## Evidence ledger

Repository-hosted acceptance is green for Core, SFTP integration, OpenSSH, FUSE, package lifecycle, Go vulnerability/licence review and container build/security/persistence on the recorded commits. The current Kubernetes schema and live kind PVC backup/restore runs are being repeated against the Ubuntu 24.04 runtime image. This is repository-hosted acceptance, not production approval. Target production CSI/storage class, representative hardware capacity/soak, independent third-party review, Couchbase Community binary distribution clearance and operator backup policy remain external release gates.

| Gate | Tested commit | Workflow run | Environment | Result |
|---|---|---|---|---|
| Core CI | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [Core CI #50254727189](https://github.com/zharia/v-sftp/actions/runs/50254727189) | GitHub-hosted Linux; Couchbase Lite C 4.1.3 | Passed: complete unit suite, Couchbase Lite and CompactFS race checks, vet, all-package compile and benchmark-harness compile. |
| SFTP integration and storage recovery | `e3732f4130ddd83b8183c4207a5e0de231effb9a` | [Integration #50252751844](https://github.com/zharia/v-sftp/actions/runs/50252751844) | GitHub-hosted Linux | Passed: SFTP protocol, transfer/disconnect semantics, backup/restore recovery regression and transfer-metric assertions. |
| OpenSSH end-to-end | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [End-to-end #50254727097](https://github.com/zharia/v-sftp/actions/runs/50254727097) | GitHub-hosted Linux with OpenSSH client | Passed: real OpenSSH SFTP client interoperability against the CompactFS-backed service. |
| Kernel-mounted FUSE | `3c70b67e5a0aecd3e51f78befdd7e2710e7b0964` | [FUSE acceptance #50252143253](https://github.com/zharia/v-sftp/actions/runs/50252143253) | GitHub-hosted Linux with kernel FUSE | Passed: actual VFS lifecycle, dentry invalidation, stable open-descriptor snapshot, truncate, rename, unlink and remount persistence. |
| Container persistence | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [Container acceptance #50254727063](https://github.com/zharia/v-sftp/actions/runs/50254727063) | GitHub-hosted Docker runner | Passed: hardened non-root image and persistent account/filesystem state across container restart. |
| Kubernetes manifest and image validation | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [Kubernetes validation #50254727071](https://github.com/zharia/v-sftp/actions/runs/50254727071) | GitHub-hosted Linux; Kustomize/schema and image build | Passed. |
| Kubernetes live deployment and PVC backup/restore | `46bbea31908e808b0f051b4fe5f31f05d2dc6267` | [Live Kubernetes acceptance #50254727066](https://github.com/zharia/v-sftp/actions/runs/50254727066) | Disposable kind cluster | Passed: deploy, readiness, SFTP transfer, cold PVC backup, post-backup mutation, restore, original content verification and host-key identity preservation. Readiness probes run from the runner; the production image remains curl-free. |
| Debian package and manual validation | `e3732f4130ddd83b8183c4207a5e0de231effb9a` | [Package validation #50252751665](https://github.com/zharia/v-sftp/actions/runs/50252751665) | Clean Debian Bookworm environment | Passed: package build/install, native runtime linkage, installed manuals and storage-directory permission assertions. |


Production CSI/storage-class restore, target-host writable FUSE acceptance, and production-hardware capacity/soak testing remain external gates and must not be inferred from repository-hosted CI.

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, passing CI on the exact commit, and documentation of remaining limitations. A release tag is not a substitute for acceptance evidence.


## Scope clarification — 18 December 2026

Preceding-release rollback testing and rollback tooling are **deferred future work**, not release acceptance criteria. This is an explicit scope decision, not a claim that rollback has been tested. The required backup integrity, cold restore, interrupted-restore safety and preservation of the prior data tree remain in scope and have repository-hosted acceptance evidence. No production approval is implied by this scope change.


## Current validated baseline — 18 December 2026

| Validation | Run | Result |
|---|---:|---|
| Core CI, race tests, vet, compile and manager capacity/readiness | [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) | Passed |
| SFTP protocol, encrypted cold backup/restore and interrupted-restore SIGTERM preservation | [#50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929) | Passed |
| OpenSSH interoperability | [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) | Passed |
| Kernel-mounted FUSE lifecycle | [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) | Passed on repository runner; writable FUSE approval separate |
| Storage benchmarks and 32-volume resource envelope | [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50339307837) | Passed |
| Kubernetes schema/image validation | [#50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115) | Passed |
| Live kind PVC cold backup/restore | [#50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088) | Passed |
| Go vulnerability and dependency licence audit | [#50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244) | Passed |
| Non-root container, persistent-state/log restart, SBOM, fail-closed Grype gate and deterministic application payload | [#50354818715](https://github.com/zharia/v-sftp/actions/runs/50354818715) | Passed |
| Debian package lifecycle, release package/SBOM and systemd descriptor-limit validation | [#50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214) | Passed |

The initial descriptor-budget acceptance batch on [`b875359`](https://github.com/zharia/v-sftp/commit/b875359b5bd5ecd7cd0410bcfc401f5f7c00258f) passed Core #50335816779, SFTP integration #50335817016, Debian package #50335817009, container #50335816935, Kubernetes schema #50335816793, live PVC #50335823383 and security audit #50335816785. Subsequent final Core, integration, OpenSSH, FUSE, storage, Kubernetes, package, Go security and fail-closed container evidence is linked in the current validated baseline table above. A later whole-rootfs reproducibility assertion failed in Container #50351183492 because it compared mutable OS package-layer content, despite equal application executable hashes. The over-broad assertion has been replaced on [`c934c57`](https://github.com/zharia/v-sftp/commit/c934c573b8f93d26fe1968a4883cf9748ba8c96f) with checks of deterministic application binaries and service storage-directory ownership/modes. The corrected deterministic-payload step passed in Container #50354818715: all three application executable hashes and service storage-directory ownership/mode/type metadata matched across clean builds. The complete Container workflow #50354818715 subsequently passed, including the fail-closed Ubuntu High-severity Grype gate, SBOM, provenance, non-root startup and persistent-state restart. Retained vulnerability report: [artifact 17253491853](https://github.com/zharia/v-sftp/actions/runs/50354818715/artifacts/17253491853); SBOM/image: [artifact 17252667419](https://github.com/zharia/v-sftp/actions/runs/50354818715/artifacts/17252667419). Production approval is not inferred from repository CI alone.

The CompactFS capacity artifact is [17247725477](https://github.com/zharia/v-sftp/actions/runs/50339307837/artifacts/17247725477). It records 32 account volumes, approximately 15.1 MiB RSS growth, 8,265 total open descriptors, 354 total goroutines and the corresponding metadata/object/raw-writeback disk footprint. The daemon validates the calculated descriptor budget before listening; default configuration requires 9,024 descriptors and the packaged systemd unit sets `LimitNOFILE=65536`.

Two clean no-cache amd64 builds produced identical SHA-256 hashes for `v-sftp`, `v-sftp-migrate-accounts` and `v-sftp-migrate-filesystem` in Container #50354818715. The four service storage directories also matched on ownership/mode/type. OCI image config/layer digests are not a current product guarantee; full OCI reproducibility is optional future work. Encrypted backup acceptance verifies recipient enforcement, checksum verification, decryption and full restore. The restore-interruption harness injects SIGTERM during the directory swap and verifies preservation of the previous live data. Disk-capacity regressions verify ENOSPC/EDQUOT propagation and ambiguous-commit handling after metadata sync failure.

The controlling engineering audit is [WORKSTREAM_AUDIT.md](WORKSTREAM_AUDIT.md). Production approval remains **NOT APPROVED** pending the external release-owner gates above. Preceding-release rollback rehearsal is a potential future feature only. Clean fresh provisioning is the supported path; all extant data is seeded development data, so production data migration is not required.


## Writable FUSE qualification — 18 December 2026

The repository FUSE acceptance mounts the real CompactFS adapter through the Linux kernel and exercises writes and namespace changes. It now explicitly verifies that `fsync` persists staged content without publishing it, that the previous committed version remains visible until successful handle release, and that existing open descriptors retain their original inode after atomic replacement. This is repository functional qualification; production enablement still requires execution on the intended target host with its actual kernel, FUSE helper, service identity and mount/security policy. Do not describe the feature as unimplemented or as merely lifecycle-tested.


## Writable FUSE qualification update — 18 December 2026

Repository-level writable FUSE functional acceptance is PASS. The Linux kernel-mounted workflow [#50370194254](https://github.com/zharia/v-sftp/actions/runs/50370194254) exercised actual kernel-mounted create/write, fsync-before-release visibility, release publication, stable old-reader snapshots, sparse extension, truncate, rename, unlink and remount persistence.

This does not close the target-host gate. Production approval still requires the same acceptance on the intended host kernel and FUSE helper, using the actual service identity, mount options and host security policy. Writable FUSE remains a separately gated capability and is not an SFTP GA prerequisite.

The current consolidated engineering evidence and technical follow-through are in [the storage-adapter status](workstreams/storage-adapter-status.md).

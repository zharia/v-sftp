# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** Current source acceptance includes Core #50339307841, SFTP integration #50339308121, OpenSSH #50339307933, kernel FUSE #50339307865, Debian package #50331211593, Go security/licence audit #50346460474 and container acceptance #50346524402. Container acceptance built the Ubuntu 24.04 runtime, generated an SBOM/provenance attestation, passed the Grype High-severity threshold and passed non-root persistent-state restart. Encrypted cold-backup/restore script acceptance is included in Integration #50339308121. Kubernetes schema #50346460471 and live kind PVC backup/restore #50346460467 passed against the updated Dockerfile. A checkbox is complete only when implementation, regression/acceptance evidence and passing CI exist for the exact code being promoted.

## Release decision

- [ ] Release and operational owners identified.
- [x] Preceding-release rollback rehearsal explicitly excluded from current release scope; optional future feature only.
- [x] Supported deployment profile documented: Linux, one v-sftp process, Couchbase Lite account database plus CompactFS account volumes on one persistent data volume.
- [ ] Every P0 gate below closed with reproducible evidence. Operator backup policy and Couchbase binary distribution clearance remain outstanding; production approval is therefore withheld.
- [ ] Applicable P1 gates closed or an explicit exception approved.
- [x] Fresh install, account provisioning, encrypted cold backup/decryption/restore, and disposable-kind PVC cold backup/restore rehearsals passed in Integration #50339308121 and Kubernetes live acceptance #50339307953. Production-target CSI/backup policy rehearsal remains external.
- [x] Go dependency vulnerability scan, Go licence inventory and CycloneDX module SBOM generated; container SBOM, Grype scan and provenance attestation generated in CI. Couchbase Community binary distribution clearance remains a separate legal gate.
- [ ] Release notes, checksums, approved version/tag and operator upgrade instructions published.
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
- [x] Random-offset writes, append, sparse extension, truncate and read-your-writes behave consistently; Core CI #50339307841 and Integration #50339308121 passed.
- [x] Sparse files use chunk-indexed references; logical holes do not allocate dense chunk-reference arrays; Core CI #50339307841 passed.
- [x] Unsupported UID/GID ownership changes fail explicitly; kernel FUSE acceptance #50339307865 passed.
- [x] Tests cover adversarial paths, Unicode names, large logical sparse files, concurrent directory operations and account isolation; Core #50339307841 and Integration #50339308121 passed.
- [x] POSIX filename handling is consistent across SFTP and FUSE, including backslash as a valid Linux filename character; Core #50339307841 and FUSE #50339307865 passed.
- [x] SFTP rename requires both delete and write permission; mkdir honours the requested mode and applies the configured SFTP umask; Integration #50339308121 passed.
- [x] FUSE create/open flags preserve existing data unless O_TRUNC is set, failed release/setattr aborts staged writes, and ownership matches the mounting service identity; FUSE #50339307865 passed.
- [x] No filesystem payload bytes or host root paths are stored in account documents or ordinary payload files; Core CI #50339307841 passed.

## P0 — Staged writes, durability and recovery

- [x] Successful close atomically publishes complete file content and metadata; Close synchronises the namespace commit before success is returned. Core CI #50339307841 passed.
- [x] Sync persists recoverable staged state without publishing it; the previous version remains visible until Close publishes the replacement. Core CI #50339307841 passed.
- [x] Abort never publishes; Core CI #50339307841 passed.
- [x] Failed close, process crash or disconnect never exposes a partial replacement. Subprocess crash tests terminate after Sync/before publication and after Close/after publication; Integration #50339308121 and Core #50339307841 passed.
- [x] CompactFS recovery, after acquiring exclusive volume ownership, reclaims abandoned private staging inodes without changing the last published namespace; Core CI #50339307841 passed.
- [x] In-process writer reservations and publication conflicts prevent two active writers from silently overwriting one another; Core CI #50339307841 and Integration #50339308121 passed.
- [x] Tests cover failed close, explicit abort, disconnect, process restart and replacement of an existing file; Core #50339307841 and Integration #50339308121 passed.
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
- [x] Backup fails closed on missing CompactFS roots, symlinked roots, unsafe archive parents, unsupported symlink entries and injected archive-read failure; `TestColdBackupRestoreRoundTrip` passed Core #50339307841 and Integration #50339308121.

## P0 — SFTP protocol and FUSE acceptance

- [x] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps; End-to-end #50339307933 passed.
- [x] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths, 16 MiB files, 300 small files, deep paths and sparse logical files; Integration #50339308121 passed.
- [x] A second independent SFTP client is tested: OpenSSH client acceptance #50339307933 passed against the CompactFS-backed service.
- [x] SFTP and standalone Linux FUSE use the same CompactFS account-volume layout; Couchbase Lite is account storage only.
- [x] The shared process lock enforces exclusive ownership across independent processes; Core CI #50254727189 passed the cross-process contention test. Daemon and standalone FUSE both open the same Couchbase Lite engine lock. Target-host handover remains part of separate FUSE approval.
- [x] FUSE tests cover create, read, write, flush/fsync, release, random-offset replacement, dentry invalidation after atomic publication, rename, unlink, truncate, sparse reads and restart/remount recovery against CompactFS.
- [x] FUSE ownership presentation and unsupported operations are documented.
- [x] FUSE is explicitly excluded from SFTP GA. Writable FUSE remains experimental and unapproved until its separate target-host mount, unmount-failure and operational-handover gates are satisfied; this is not an SFTP production blocker.

## P0 — SSH identity and authentication

- [x] Host keys are created atomically, opened without following symlinks, are regular files and have restrictive permissions; account and filesystem roots reject broad directory permissions. Core CI #50339307841 passed the corresponding regression suite.
- [x] The local admin control socket is created beneath a canonical, non-group/world-writable directory and has mode 0600; active sockets cannot be replaced and stale sockets are reclaimed only after inode revalidation. Core CI #50339307841 passed parent, socket lifecycle, protocol-bound and peer-credential regression tests.
- [x] Existing host identity survived container/Pod replacement, cold restore and Debian upgrade/removal/reinstall sentinel acceptance; Container #50267857382, Kubernetes live #50339307953 and Package #50338429057 passed.
- [x] Host-key backup, restore, replacement and rotation are documented and tested; Core #50339307841 and live PVC restore #50339307953 passed.
- [x] Password and public-key authentication cover valid, invalid, disabled and malformed credentials.
- [x] Authentication failures do not reveal whether a username exists or which credential check failed; auth callback regression tests passed Core #50339307841.
- [x] Global connection admission (256), per-source/account authentication rate limits and per-account authenticated session cap (default 8) are implemented and tested; Core #50339307841 passed.
- [x] Passwords, private keys, credentials, connection strings and file contents are not emitted by authentication/session diagnostics; log-redaction regression passed Core #50339307841.
- [x] Permission changes and disablement apply to new session snapshots; existing sessions retain the authentication-time snapshot and require termination for immediate revocation. `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` passed Core #50339307841.
- [x] Permission changes and disablement apply to new session snapshots; existing sessions retain the authentication-time snapshot and require termination for immediate revocation. `TestPermissionChangesAndDisablementApplyToNewSessionSnapshots` passed Core #50339307841.

## P0 — Deployment

- [ ] Full OCI image/layer reproducibility and immutable release publication remain open. Base images are digest-pinned; the three application executables must match SHA-256 across two clean builds (Container #50346524402). OS/package-manager layers still differ, so the image is not claimed reproducible. Release tags/assets require an approved version.
- [x] Container image, Debian post-install/upgrade and Kubernetes PVC initialisation provision Couchbase Lite and CompactFS roots with mode `0700`; container and disposable-kind acceptance runs start the application as UID/GID 10001. Container #50339307941 and package #50338429057 pass; Kubernetes schema validation #50339308752 passes.
- [x] Runtime image runs non-root, drops capabilities, prevents privilege escalation and uses a read-only root filesystem.
- [x] Couchbase Lite account state, CompactFS account volumes and host key persist across container/Pod replacement.
- [x] Container acceptance #50339307941 verifies the persistent log file remains readable after restart against the same data volume.
- [x] Real-daemon SIGTERM acceptance passed Integration #50339308121: readiness withdrawal, stopped SSH accepts, active-upload forced transport close, handler exit before storage-engine close, preservation of the prior committed file, clean restart and SIGINT shutdown. The configurable drain is 1–30 seconds (default 20); systemd/Kubernetes supervisor grace is 45 seconds.
- [x] Startup, liveness and readiness probes are tested against dependency failures.
- [x] The single-replica PVC profile, persistent data-root layout and disposable-kind cold restore are documented and validated (#50339308752; live restore #50339307953 pending). Production CSI/access-mode/capacity/expansion acceptance remains external.
- [ ] Network exposure restricts SFTP and database traffic; health/metrics endpoints are not public. The deployment owner must apply cluster-specific NetworkPolicy/ingress ACLs; repository manifests do not invent a client source CIDR.
- [x] Kubernetes manifests pass schema validation and a disposable kind-cluster live deploy, non-root startup, SFTP transfer and cold PVC backup/restore rehearsal (#50339308752 and #50339307953). Target-cluster CSI and upgrade acceptance remain external.
- [x] Single-process/single-replica deployment remains the supported profile; the manifest uses one replica and a Recreate strategy. Shared multi-replica storage remains unsupported.
- [x] Exclusive ownership between the SFTP daemon, standalone FUSE mount and backup/restore is enforced by the shared process lock; cross-process contention and abrupt-exit release tests passed Core #50339307841.

## P1 — Operations and recoverability

- [x] Startup validates required environment values, CompactFS volume/cache limits and the calculated `RLIMIT_NOFILE` budget before binding listeners; `resource_limits_test.go` covers the descriptor budget and fail-closed errors. Core CI #50339307841 passed.
- [ ] Actual PID-1-managed systemd start/stop/restart/failure-restart acceptance remains target-host validation. Static unit syntax and `LimitNOFILE=65536` are checked by package validation; daemon SIGTERM/SIGINT drain and restart behaviour pass SFTP integration #50339308121.
- [x] Liveness and readiness distinguish process health from database/storage readiness.
- [x] Zap structured logging is used; authentication/session log-redaction regression tests verify usernames, passwords and key markers are absent. Core CI #50339307841 passed.
- [x] **IMPLEMENTED — REPOSITORY VALIDATED:** The private `/metrics` endpoint exports aggregate SSH connection, authentication, SFTP byte, active-writer, writer-publication latency/failure, storage-error, account-database-error and storage bytes/inode capacity metrics without user-controlled labels. Core CI #50252751649 and SFTP integration #50252751844 passed. Target scrape ACLs and alert thresholds remain operator gates.
- [x] Prometheus alert templates in `deploy/monitoring/v-sftp-alerts.yaml` cover target unavailability, database/storage errors, publication failures, free-byte/inode exhaustion and sustained staged-writer pressure. Active-writer pressure is a proxy, not an exact staging-byte growth metric; thresholds require deployment tuning.
- [x] Non-secret effective settings are available in `/etc/v-sftp/v-sftp.env` and the installed systemd unit; Kubernetes non-secret settings are in the ConfigMap. Secret values are not exposed through `/metrics` or health endpoints. No secret-dumping diagnostic command is provided.
- [x] Recipient-based age encryption is implemented in the cold-backup utility; mandatory mode fails closed without a recipient. Integration #50339308121 exercises encryption, encrypted checksum verification, decryption, full restore and missing-recipient rejection.
- [ ] Release owner provisions/escrows the age identity, off-host backup target, retention/access controls, and approves RPO/RTO. A local encrypted archive alone is not an off-host backup.
- [x] Restore is tested into a clean environment, including users, permissions, filesystem metadata, blobs and host identity.

## P1 — Packaging and upgrades

- [x] Debian clean install, synthetic higher-version upgrade, removal and reinstall are tested; Package validation #50338429057 passed.
- [x] RPM is explicitly unsupported and is not advertised.
- [x] Nix package and NixOS module are explicitly unsupported and are not advertised.
- [x] The supported release claim is Linux amd64 only; GoReleaser package/archive validation passed in #50338429057. No other OS or architecture is claimed.
- [x] Package ownership, permissions, service hardening, runtime library resolution and directory creation are verified; Package validation #50338429057 passed.
- [x] Uninstall preserves user data, configuration, databases and host keys unless explicit purge is requested; package lifecycle sentinel acceptance #50338429057 passed.
- [x] Fresh installation and clean account provisioning passed container #50339307941, package #50338429057 and disposable-kind #50339308752 acceptance. Preceding-release rollback remains a potential future feature only.

## P2 — Performance and capacity

- [x] Measured throughput/latency/concurrency/memory/database-growth baselines are recorded in `BENCHMARKS.md`. Formal product SLOs remain a release-owner decision and are not inferred from CI benchmarks; these baselines are not service guarantees.
- [x] BENCHMARKS.md records small/large SFTP transfers, sequential and random-offset writes, sparse-file behaviour, concurrent clients and the 32-volume resource envelope. Sustained production soak remains external under P2-SOAK-01.
- [x] Chunk/writeback changes are retained only with paired benchmark or allocation evidence; the unpaired 16 MiB staging-pool experiment was reverted and documented in `BENCHMARKS.md`.
- [x] `docs/OPERATIONS_TROUBLESHOOTING.md` records storage-root bytes/inodes monitoring, 32-volume memory/FD/disk envelope, raw-cache sizing and ENOSPC/EDQUOT handling. No per-account byte/file quota is claimed.
- [x] Repository-runner 32-volume capacity envelope passed in Storage backend benchmarks #50334449835 (artifact `17244840992`). The daemon validates RLIMIT_NOFILE against the configured volume budget; packaged systemd sets `LimitNOFILE=65536`. Target-hardware sustained soak remains an external capacity gate.
- [ ] Sustained soak on representative production hardware/storage remains external acceptance (EXT-03); repository CI capacity envelope is not a soak test.

## Proposed supported deployment matrix

This is a target matrix, not a claim that production acceptance has passed.

| Deployment mode | Intended status | Required gate |
|---|---|---|
| Linux amd64, one process, Couchbase Lite accounts + CompactFS filesystem volumes | Initial GA candidate; not production-approved | Final storage/SFTP/recovery/backup acceptance and operational sign-off |
| Multiple server processes / replicas sharing storage | Unsupported / deferred | Cross-process database, volume-lease and host-key coordination proof |
| Writable Linux FUSE | Experimental; separate approval required | Target-host kernel mount, lifecycle and failure acceptance |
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


## Latest repository validation — 18 December 2026

The current implementation and acceptance suite were consolidated on commit `8191ff99724e55ea3bb89be1cd72c37ebda45efa`; Debian package lifecycle hardening is on the subsequent workflow-only commit `903852d05aff05aab96bc7d808e0be9afafff2cc`.

| Gate | Workflow | Result |
|---|---|---|
| Core unit tests, race checks, vet and compile | [#50260885543](https://github.com/zharia/v-sftp/actions/runs/50260885543) | Passed |
| SFTP protocol, disconnect/reconnect and cold backup/restore integration | [#50260885626](https://github.com/zharia/v-sftp/actions/runs/50260885626) | Passed |
| OpenSSH client interoperability | [#50260610660](https://github.com/zharia/v-sftp/actions/runs/50260610660) | Passed |
| Actual kernel-mounted FUSE lifecycle, metadata, chown and link rejection | [#50260885546](https://github.com/zharia/v-sftp/actions/runs/50260885546) | Passed |
| Non-root container persistence/restart acceptance | [#50260885518](https://github.com/zharia/v-sftp/actions/runs/50260885518) | Passed |
| Kubernetes manifest and image validation | [#50260885586](https://github.com/zharia/v-sftp/actions/runs/50260885586) | Passed |
| Disposable-kind PVC cold backup/restore | [#50260885538](https://github.com/zharia/v-sftp/actions/runs/50260885538) | Passed |
| Debian package install, upgrade, remove/reinstall and persistence | [#50261428091](https://github.com/zharia/v-sftp/actions/runs/50261428091) | Passed |

The Debian acceptance now verifies that the generated package contains an executable `postinst`, creates the service account, installs correct private data roots and runtime dependencies, and preserves account-store, CompactFS, host-key and configuration sentinels through upgrade, removal and reinstall. Lifecycle scripts in Git are mode `100755`; persistence sentinels are written as the service account so the test also works with restricted container capabilities.

Repository-hosted acceptance is green. Production approval remains **not granted** pending operator-approved off-host backup/retention/access controls/RPO/RTO; written Couchbase Lite Community binary distribution clearance for external image distribution; independent third-party security review; target CSI/storage-class restore; representative hardware capacity/soak; and target monitoring/network/secret configuration. The Ubuntu 24.04 image passed Grype's High-severity threshold in Container acceptance #50339307941; no High/Critical image findings blocked that run. FUSE approval remains separate and is not implied. The product makes no unconditional hardware power-loss guarantee beyond fsync. The 32-volume repository-runner capacity envelope is recorded in Storage benchmarks #50334449835; the packaged systemd unit sets `LimitNOFILE=65536`, and startup validates the configured RLIMIT_NOFILE budget (9,024 required by default). Preceding-release rollback rehearsal is a potential future feature only. Clean fresh provisioning is the supported path; all extant data is seeded development data, so production data migration is not required.


## Scope clarification — 18 December 2026

Preceding-release rollback testing and rollback tooling are **deferred future work**, not release acceptance criteria. This is an explicit scope decision, not a claim that rollback has been tested. The required backup integrity, cold restore, interrupted-restore safety and preservation of the prior data tree remain in scope and have repository-hosted acceptance evidence. No production approval is implied by this scope change.


## Current validated baseline — 18 December 2026

| Validation | Run | Result |
|---|---:|---|
| Core CI, race tests, vet and compile | [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) | Passed |
| SFTP protocol, disk-capacity failure semantics and encrypted cold backup/restore | [#50339308121](https://github.com/zharia/v-sftp/actions/runs/50339308121) | Passed |
| OpenSSH interoperability | [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) | Passed |
| Kernel-mounted FUSE lifecycle | [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) | Passed on repository runner; writable FUSE approval separate |
| Storage benchmarks and 32-volume resource envelope | [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531) | Passed |
| Kubernetes schema/image validation | [#50346460471](https://github.com/zharia/v-sftp/actions/runs/50346460471) | Passed |
| Live kind PVC cold backup/restore | [#50346460467](https://github.com/zharia/v-sftp/actions/runs/50346460467) | Passed |
| Go vulnerability and dependency licence audit | [#50346460474](https://github.com/zharia/v-sftp/actions/runs/50346460474) | Passed |
| Non-root container persistent-state/log restart | [#50346524402](https://github.com/zharia/v-sftp/actions/runs/50346524402) | Passed |
| Debian package, systemd unit syntax and descriptor-limit validation | [#50340523262](https://github.com/zharia/v-sftp/actions/runs/50340523262) | Passed |

The CompactFS capacity artifact is [17247725477](https://github.com/zharia/v-sftp/actions/runs/50341766531/artifacts/17246840097). It records 32 account volumes, 15.1 MiB RSS growth, 8,265 total open descriptors, 354 total goroutines and the corresponding metadata/object/raw-writeback disk footprint. The daemon validates the calculated descriptor budget before listening; default configuration requires 9,024 descriptors and the packaged systemd unit sets `LimitNOFILE=65536`.

Two clean no-cache amd64 builds produced identical SHA-256 hashes for `v-sftp`, `v-sftp-migrate-accounts` and `v-sftp-migrate-filesystem` in Container #50346524402. The OCI image config/layer digests still differ because OS/package-manager layers are not byte-reproducible; no full OCI reproducibility claim is made. The age-encrypted backup acceptance verifies recipient enforcement, checksum verification, decryption and full restore. Disk-capacity regressions verify ENOSPC/EDQUOT propagation, preservation of the previously published file on failed staged uploads, and explicit ambiguous-commit handling when the metadata durability barrier fails after rename. Prometheus alert templates are provided at `deploy/monitoring/v-sftp-alerts.yaml`; active-writer pressure is a proxy, not a staged-byte growth metric.

The controlling engineering audit is [WORKSTREAM_AUDIT.md](WORKSTREAM_AUDIT.md). Production approval remains **NOT APPROVED** pending the external release-owner gates above. Preceding-release rollback rehearsal is a potential future feature only. Clean fresh provisioning is the supported path; all extant data is seeded development data, so production data migration is not required.

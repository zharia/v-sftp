# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** A checkbox is complete only when implementation, regression/acceptance evidence, and passing CI exist for the exact commit being promoted.

## Release decision

- [ ] Release and operational owners identified.
- [x] Supported deployment profile documented: Linux, one v-sftp process, Couchbase Lite account database plus CompactFS account volumes on one persistent data volume.
- [ ] Every P0 gate below closed with reproducible evidence.
- [ ] Applicable P1 gates closed or an explicit exception approved.
- [ ] Clean installation, account provisioning, backup and restore rehearsals completed.
- [ ] Security/dependency review completed; release notes, checksums, SBOM and rollback instructions published.
- [ ] Go-live approval recorded.

## P0 — Filesystem integrity and confinement

- [ ] All virtual paths are confined to the authenticated account root. Traversal, absolute-path tricks, malformed names and cross-account access are rejected.
- [ ] Namespace mutations are atomic: exclusive create, mkdir, rename, unlink and rmdir.
- [ ] Stable node identity survives rename.
- [ ] Open readers retain a stable document/blob snapshot across replacement and unlink.
- [ ] Random-offset writes, append, sparse extension, truncate and read-your-writes behave consistently.
- [ ] Sparse files use chunk-indexed references; logical holes do not allocate dense chunk-reference arrays.
- [ ] Unsupported UID/GID ownership changes fail explicitly.
- [ ] Tests cover adversarial paths, Unicode names, large logical sparse files, concurrent directory operations and account isolation.
- [ ] POSIX filename handling is consistent across SFTP and FUSE, including backslash as a valid Linux filename character.
- [ ] SFTP rename requires both delete and write permission; mkdir honours the requested mode and applies the configured SFTP umask.
- [ ] FUSE create/open flags preserve existing data unless O_TRUNC is set, failed release/setattr aborts staged writes, and ownership matches the mounting service identity.
- [ ] No filesystem payload bytes or host root paths are stored in account documents or ordinary payload files.

## P0 — Staged writes, durability and recovery

- [ ] Successful close atomically publishes complete file content and metadata.
- [ ] Sync persists recoverable staged state without publishing it.
- [ ] Abort never publishes.
- [ ] Failed close, process crash or disconnect never exposes a partial replacement.
- [ ] CompactFS recovery, after acquiring exclusive volume ownership, reclaims abandoned private staging inodes without changing the last published namespace.
- [ ] In-process writer reservations and publication conflicts prevent two active writers from silently overwriting one another.
- [ ] Tests cover failed close, explicit abort, disconnect, process restart and replacement of an existing file.
- [ ] Cross-process volume ownership is rejected before a second daemon, FUSE mount or backup process can open the same account volume.
- [ ] CompactFS local recoverable writeback, metadata sync and backend-drain durability boundaries are documented and verified for the chosen SFTP acknowledgement policy.

## P0 — Native dependency and persistence

- [x] Couchbase Lite C version is pinned and installed by CI/package build for the account store; CompactFS is pinned in go.mod for SFTP and Linux FUSE filesystem storage.
- [x] Release binaries are built with CGo enabled and linked against the supported native library.
- [x] Runtime library availability is verified in a clean Debian Bookworm package-install environment; package metadata provisions it.
- [x] The Couchbase Lite account database and the complete CompactFS account-volume tree are persisted together.
- [x] Account documents, username indexes and the account-ID sequence share the Couchbase Lite account database; CompactFS metadata, immutable objects and raw writeback are included in cold backup/restore.
- [x] No SQL runtime backend, filesystem backend selector or host-directory fallback remains in the live data path; the legacy filesystem migration is outside the supported production path.
- [x] Couchbase Lite account/authentication transactions use Full Sync and atomically commit account, username index and ID sequence changes; clean-restart and abrupt-process-exit recovery checks passed in Core CI #50252751649 on the final implementation SHA.
- [x] Backup/restore preserves the Couchbase Lite account database, all CompactFS account volumes and the SSH host key as one cold data-directory snapshot.
- [x] Restore is tested together with account documents and SSH host identity.

## P0 — SFTP protocol and FUSE acceptance

- [ ] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps.
- [ ] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths and large files.
- [x] A second independent SFTP client is tested: the OpenSSH client acceptance workflow #50251764351 passed against the CompactFS-backed service.
- [x] SFTP and standalone Linux FUSE use the same CompactFS account-volume layout; Couchbase Lite is account storage only.
- [x] The shared process lock enforces exclusive ownership across independent processes; Core CI #50254727189 passed the cross-process contention test. Daemon and standalone FUSE both open the same Couchbase Lite engine lock. Target-host handover remains part of separate FUSE approval.
- [x] FUSE tests cover create, read, write, flush/fsync, release, random-offset replacement, dentry invalidation after atomic publication, rename, unlink, truncate, sparse reads and restart/remount recovery against CompactFS.
- [x] FUSE ownership presentation and unsupported operations are documented.
- [ ] Writable FUSE receives separate approval; SFTP production readiness does not imply FUSE production readiness.

## P0 — SSH identity and authentication

- [x] Host keys are created atomically, opened without following symlinks, are regular files and have restrictive permissions; account and filesystem roots reject broad directory permissions. Core CI #50252751649 passed the corresponding regression suite.
- [x] The local admin control socket is created beneath a canonical, non-group/world-writable directory and has mode 0600; active sockets cannot be replaced and stale sockets are reclaimed only after inode revalidation. Core CI #50252751649 passed parent, socket lifecycle, protocol-bound and peer-credential regression tests.
- [ ] Existing host identity survived container/Pod replacement and cold restore in Container acceptance #50252751686 and Kubernetes live acceptance #50253420118. Debian upgrade/removal/reinstall sentinel acceptance has been added to `package.yml` but awaits its post-change workflow result.
- [ ] Host-key backup, restore, replacement and rotation are documented and tested.
- [x] Password and public-key authentication cover valid, invalid, disabled and malformed credentials.
- [ ] Authentication failures do not reveal whether a username exists or which credential check failed.
- [ ] Connection, authentication-attempt and concurrent-session limits are tested.
- [ ] Passwords, private keys, credentials, connection strings and file contents never enter logs.

## P0 — Deployment

- [ ] OCI image builds reproducibly for every claimed architecture and is published with immutable tags, provenance and an SBOM.
- [ ] Container image, Debian post-install/upgrade and Kubernetes PVC initialisation provision Couchbase Lite and CompactFS roots with mode `0700`; the application runtime must start successfully as UID/GID 10001.
- [x] Runtime image runs non-root, drops capabilities, prevents privilege escalation and uses a read-only root filesystem.
- [x] Couchbase Lite account state, CompactFS account volumes and host key persist across container/Pod replacement.
- [ ] Log-file continuity across container/Pod replacement is explicitly tested.
- [ ] Validate SIGTERM shutdown end to end: readiness withdrawal, stopped SSH accepts, graceful drain, forced transport close, handler exit before storage-engine close, and supervisor timeout alignment. The implementation now waits for handler exit after closing transports; systemd and Kubernetes grace periods are configured to 45 seconds.
- [x] Startup, liveness and readiness probes are tested against dependency failures.
- [ ] PVC restore, storage class, access mode, capacity and expansion policy are documented.
- [ ] Network exposure restricts SFTP and database traffic; health endpoints are not public.
- [x] Kubernetes manifests pass schema validation and a disposable kind-cluster live deploy, non-root startup, SFTP transfer and cold PVC backup/restore rehearsal (#50252751750 and #50253420118). Target-cluster CSI, upgrade and rollback remain external.
- [x] Single-process/single-replica deployment remains the supported profile; the manifest uses one replica and a Recreate strategy. Shared multi-replica storage remains unsupported.
- [ ] Verify exclusive ownership between the SFTP daemon, standalone FUSE mount, backup/restore; no two processes may open the same account volumes concurrently.

## P1 — Operations and recoverability

- [ ] Startup validates configuration and fails with actionable errors before accepting connections.
- [ ] systemd start, stop, restart, upgrade and failure-restart behaviour are tested.
- [x] Liveness and readiness distinguish process health from database/storage readiness.
- [ ] Structured logs provide useful correlation without credentials or private data.
- [x] **IMPLEMENTED — REPOSITORY VALIDATED:** The private `/metrics` endpoint exports aggregate SSH connection, authentication, SFTP byte, active-writer, writer-publication latency/failure, storage-error, account-database-error and storage bytes/inode capacity metrics without user-controlled labels. Core CI #50252751649 and SFTP integration #50252751844 passed. Target scrape ACLs and alert thresholds remain operator gates.
- [ ] Alerts cover service unavailability, database errors, staging growth and disk exhaustion.
- [ ] Operators can inspect effective configuration without exposing secrets.
- [ ] Backup retention, encryption, off-host storage, access control, RPO and RTO are defined and demonstrated.
- [x] Restore is tested into a clean environment, including users, permissions, filesystem metadata, blobs and host identity.

## P1 — Packaging and upgrades

- [ ] Debian clean install, upgrade, service restart and removal are tested.
- [x] RPM is explicitly unsupported and is not advertised.
- [x] Nix package and NixOS module are explicitly unsupported and are not advertised.
- [ ] Release archives run on every claimed OS and architecture.
- [ ] Package ownership, permissions, service hardening, runtime library resolution and directory creation are verified.
- [ ] Uninstall preserves user data, configuration, databases and host keys unless explicit purge is requested.
- [ ] Clean-install and rollback instructions are tested; rollback does not depend on preserving seeded development data.

## P2 — Performance and capacity

- [ ] Performance targets are stated for throughput, latency, concurrency, memory and database growth.
- [ ] Benchmarks cover small and large files, sequential and random I/O, sparse files, concurrent clients and sustained operation.
- [ ] Chunk size and write coalescing are tuned only from benchmark evidence.
- [ ] Capacity guidance covers database size, blob growth, staging volume and disk exhaustion.
- [ ] Capacity-test the configured `FILESYSTEM_MAX_OPEN_VOLUMES` limit and memory/file-descriptor footprint. The manager intentionally retains volumes until shutdown and fails closed at the cap; it does not evict volumes because safe eviction requires operation/writer/open-handle leases that the current storage interface does not expose.
- [ ] Soak testing demonstrates no leaks, unbounded growth or degraded correctness.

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
| Linux archive | Linux amd64 only | Clean-host runtime-library and execution validation |
| RPM, Nix, Windows, macOS, non-amd64 | Unsupported | Do not advertise or deploy |

## Evidence ledger

The final repository-hosted validation has completed successfully. Core CI, OpenSSH interoperability, container persistence, Kubernetes manifest/image validation and the live kind PVC cold-backup/restore rehearsal passed on final test commit `46bbea31908e808b0f051b4fe5f31f05d2dc6267`. SFTP integration and Debian package validation passed on implementation SHA `e3732f4130ddd83b8183c4207a5e0de231effb9a`; kernel-mounted FUSE passed on `3c70b67e5a0aecd3e51f78befdd7e2710e7b0964`. Documentation-only audit updates followed these runs. This is repository-hosted acceptance, not production approval. Target-host FUSE, the production CSI/storage class, representative hardware capacity/soak, dependency/security sign-off and operator policy decisions remain external release gates.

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

The repository-hosted gates above are green. Production approval is nevertheless **not granted** until the remaining environment- and operator-owned items are closed: target-host writable FUSE acceptance; target CSI/storage-class restore; representative hardware capacity/soak; independent dependency/security review; backup encryption/off-host retention/access controls; and approved alerting, RPO/RTO and operational rollback policy. Clean fresh provisioning is the supported path; all extant data is seeded development data, so production data migration is not required.

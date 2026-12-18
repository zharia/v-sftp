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
- [ ] Couchbase Lite account/authentication transactions use Full Sync and atomically commit account, username index and ID sequence changes; clean-restart and abrupt-process-exit recovery checks pass on the final commit.
- [x] Backup/restore preserves the Couchbase Lite account database, all CompactFS account volumes and the SSH host key as one cold data-directory snapshot.
- [x] Restore is tested together with account documents and SSH host identity.

## P0 — SFTP protocol and FUSE acceptance

- [ ] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps.
- [ ] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths and large files.
- [ ] A second independent SFTP client is tested.
- [x] SFTP and standalone Linux FUSE use the same CompactFS account-volume layout; Couchbase Lite is account storage only.
- [ ] Verify the process locks enforce exclusive ownership: the daemon and standalone FUSE mount cannot access the same volumes simultaneously.
- [x] FUSE tests cover create, read, write, flush/fsync, release, random-offset replacement, dentry invalidation after atomic publication, rename, unlink, truncate, sparse reads and restart/remount recovery against CompactFS.
- [x] FUSE ownership presentation and unsupported operations are documented.
- [ ] Writable FUSE receives separate approval; SFTP production readiness does not imply FUSE production readiness.

## P0 — SSH identity and authentication

- [ ] Host keys are created atomically, opened without following symlinks, are regular files and have restrictive permissions; account and filesystem roots reject broad directory permissions.
- [ ] The local admin control socket is created beneath a canonical, non-group/world-writable directory and has mode 0600; active sockets cannot be replaced and stale sockets are reclaimed only after inode revalidation.
- [ ] Existing host identity survives restart, upgrade, package reinstall and Pod replacement.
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
- [ ] Kubernetes manifests pass schema validation and a live-cluster install/upgrade/rollback rehearsal, including the PVC permission init container and non-root application startup.
- [ ] Single-process/single-replica deployment remains the supported profile until cross-process CBL coordination is proven.
- [ ] Verify exclusive ownership between the SFTP daemon, standalone FUSE mount, backup/restore; no two processes may open the same account volumes concurrently.

## P1 — Operations and recoverability

- [ ] Startup validates configuration and fails with actionable errors before accepting connections.
- [ ] systemd start, stop, restart, upgrade and failure-restart behaviour are tested.
- [x] Liveness and readiness distinguish process health from database/storage readiness.
- [ ] Structured logs provide useful correlation without credentials or private data.
- [ ] **IMPLEMENTED — VALIDATION PENDING:** The private `/metrics` endpoint exports aggregate SSH connection, authentication, SFTP byte, active-writer, writer-publication latency/failure, storage-error, account-database-error and storage bytes/inode capacity metrics without high-cardinality or identifying labels. Validate scrape access controls and alert rules in the target monitoring system.
- [ ] Alerts cover service unavailability, database errors, staging growth and disk exhaustion.
- [ ] Operators can inspect effective configuration without exposing secrets.
- [ ] Backup retention, encryption, off-host storage, access control, RPO and RTO are defined and demonstrated.
- [x] Restore is tested into a clean environment, including users, permissions, filesystem metadata, blobs and host identity.

## P1 — Packaging and upgrades

- [ ] Debian clean install, upgrade, service restart and removal are tested.
- [ ] RPM support is not advertised until Couchbase Lite runtime provisioning is validated for the target distribution.
- [ ] Nix package and NixOS module build with the native Couchbase Lite dependency on each claimed architecture.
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

The evidence table below records the earlier passing repository-hosted acceptance snapshot; it is historical and does not validate later code. The current branch's automatic push-triggered runs are being inspected, and any failed gate is being corrected before the final evidence ledger is updated. Passing repository-hosted tests do not substitute for target-host FUSE, production CSI/storage-class, production hardware soak, dependency/security review or operator approval. The supported release scope is Linux amd64; RPM, Nix, Windows, macOS and non-amd64 artifacts are not supported. The production go-live posture remains NOT APPROVED until all P0 evidence and operator decisions are recorded.

| Gate | Tested commit | Workflow run | Environment | Result |
|---|---|---|---|---|
| Core CI | `9a18fe4cce1f469d338e795424069e766b91572a` | [Core CI #50226344209](https://github.com/zharia/v-sftp/actions/runs/50226344209) | GitHub-hosted Linux; Couchbase Lite C 4.1.3 | Passed: unit tests including real Couchbase-to-CompactFS migration, both storage race checks, vet, all-package build and benchmark-harness compile. |
| SFTP integration | `282e751f7e68b9c280aa0cc5ea5bfb1e0ce72e2f` | [Integration #50226168959](https://github.com/zharia/v-sftp/actions/runs/50226168959) | GitHub-hosted Linux | Passed against CompactFS: protocol operations, random-offset write, append, truncate, rename, remove and disconnect safety. |
| OpenSSH end-to-end | `52630c2d68b92a495f48551dcfd025d1578d843a` | [End-to-end #50226078069](https://github.com/zharia/v-sftp/actions/runs/50226078069) | GitHub-hosted Linux with OpenSSH client | Passed against CompactFS: upload, download, atomic overwrite, rename and removal. |
| Kernel-mounted FUSE | `9a18fe4cce1f469d338e795424069e766b91572a` | [FUSE acceptance #50226344097](https://github.com/zharia/v-sftp/actions/runs/50226344097) | GitHub-hosted Linux with kernel FUSE | Passed: actual VFS lifecycle, post-publication dentry invalidation, stable old open descriptor, truncate, rename, unlink and remount persistence. |
| Container persistence | `9a18fe4cce1f469d338e795424069e766b91572a` | [Container acceptance #50226344219](https://github.com/zharia/v-sftp/actions/runs/50226344219) | GitHub-hosted Docker runner | Passed: hardened non-root container and persistent account/filesystem state across restart. |
| Kubernetes manifest and image validation | `9a18fe4cce1f469d338e795424069e766b91572a` | [Kubernetes validation #50226344144](https://github.com/zharia/v-sftp/actions/runs/50226344144) | GitHub-hosted Linux; Kustomize and schema validation | Passed. |
| Kubernetes live deployment and PVC backup/restore | `9a18fe4cce1f469d338e795424069e766b91572a` | [Live Kubernetes acceptance #50226344066](https://github.com/zharia/v-sftp/actions/runs/50226344066) | Disposable kind cluster | Passed: deploy, SFTP transfer, cold PVC backup, mutation, restore, original file verification and host-key identity preservation. |
| Debian package | `9a18fe4cce1f469d338e795424069e766b91572a` | [Package validation #50226344136](https://github.com/zharia/v-sftp/actions/runs/50226344136) | Clean Debian Bookworm environment | Passed: package build/install, native linkage and manual-page validation. |

Production CSI/storage-class restore, target-host writable FUSE acceptance, and production-hardware capacity/soak testing remain external gates and must not be inferred from repository-hosted CI.

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, passing CI on the exact commit, and documentation of remaining limitations. A release tag is not a substitute for acceptance evidence.

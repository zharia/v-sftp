# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** A checkbox is complete only when implementation, regression/acceptance evidence, and passing CI exist for the exact commit being promoted.

## Release decision

- [ ] Release and operational owners identified.
- [x] Supported deployment profile documented: Linux, one v-sftp process, Couchbase Lite account database plus CompactFS account volumes on one persistent data volume.
- [ ] Every P0 gate below closed with reproducible evidence.
- [ ] Applicable P1 gates closed or an explicit exception approved.
- [ ] Clean installation, upgrade, backup and restore rehearsals completed.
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
- [ ] No filesystem payload bytes or host root paths are stored in account documents or ordinary payload files.

## P0 — Staged writes, durability and recovery

- [ ] Successful close atomically publishes complete file content and metadata.
- [ ] Sync persists recoverable staged state without publishing it.
- [ ] Abort never publishes.
- [ ] Failed close, process crash or disconnect never exposes a partial replacement.
- [ ] Recovery removes expired abandoned stages and reservations while preserving unexpired writers.
- [ ] Lease ownership is checked at every stage update and publication.
- [ ] Tests cover lease expiry for both new-file creation and replacement of an existing file.
- [ ] Cross-process lease fencing and recovery are proven before multiple server processes or replicas are supported.
- [ ] CompactFS local recoverable writeback, metadata sync and backend-drain durability boundaries are documented and verified for the chosen SFTP acknowledgement policy.
- [ ] The exact durability boundary of Couchbase Lite transaction commit is documented and verified.

## P0 — Native dependency and persistence

- [x] Couchbase Lite C version is pinned and installed by CI/package build for the account store and one-time migration utility; CompactFS is pinned in go.mod for SFTP and Linux FUSE filesystem storage.
- [x] Release binaries are built with CGo enabled and linked against the supported native library.
- [x] Runtime library availability is verified in a clean Debian Bookworm package-install environment; package metadata provisions it.
- [x] The Couchbase Lite account database and the complete CompactFS account-volume tree are persisted together.
- [x] Account documents, username indexes and the account-ID sequence share the Couchbase Lite account database; CompactFS metadata, immutable objects and raw writeback are included in cold backup/restore.
- [x] No SQL runtime backend, filesystem backend selector or host-directory fallback remains in the live data path; the legacy Couchbase filesystem adapter is isolated to migration and startup-safety checks.
- [x] Backup/restore preserves the Couchbase Lite account database, all CompactFS account volumes and the SSH host key as one cold data-directory snapshot.
- [x] Restore is tested together with account documents and SSH host identity.

## P0 — SFTP protocol and FUSE acceptance

- [ ] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps.
- [ ] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths and large files.
- [ ] A second independent SFTP client is tested.
- [x] SFTP and Linux FUSE use the same CompactFS account volumes; Couchbase Lite is account storage only.
- [x] FUSE tests cover create, read, write, flush/fsync, release, random-offset replacement, dentry invalidation after atomic publication, rename, unlink, truncate, sparse reads and restart/remount recovery against CompactFS.
- [x] FUSE ownership presentation and unsupported operations are documented.
- [ ] Writable FUSE receives separate approval; SFTP production readiness does not imply FUSE production readiness.

## P0 — SSH identity and authentication

- [ ] Host keys are created atomically, reject symlinks, are regular files and have restrictive permissions.
- [ ] Existing host identity survives restart, upgrade, package reinstall and Pod replacement.
- [ ] Host-key backup, restore, replacement and rotation are documented and tested.
- [x] Password and public-key authentication cover valid, invalid, disabled and malformed credentials.
- [ ] Authentication failures do not reveal whether a username exists or which credential check failed.
- [ ] Connection, authentication-attempt and concurrent-session limits are tested.
- [ ] Passwords, private keys, credentials, connection strings and file contents never enter logs.

## P0 — Deployment

- [ ] OCI image builds reproducibly for every claimed architecture and is published with immutable tags, provenance and an SBOM.
- [x] Runtime image runs non-root, drops capabilities, prevents privilege escalation and uses a read-only root filesystem.
- [x] Couchbase Lite account state, CompactFS account volumes and host key persist across container/Pod replacement.
- [ ] Log-file continuity across container/Pod replacement is explicitly tested.
- [ ] SIGTERM stops new sessions and gives active handlers a bounded shutdown window.
- [x] Startup, liveness and readiness probes are tested against dependency failures.
- [ ] PVC restore, storage class, access mode, capacity and expansion policy are documented.
- [ ] Network exposure restricts SFTP and database traffic; health endpoints are not public.
- [ ] Kubernetes manifests pass schema validation and a live-cluster install/upgrade/rollback rehearsal.
- [ ] Single-process/single-replica deployment remains the supported profile until cross-process CBL coordination is proven.

## P1 — Operations and recoverability

- [ ] Startup validates configuration and fails with actionable errors before accepting connections.
- [ ] systemd start, stop, restart, upgrade and failure-restart behaviour are tested.
- [x] Liveness and readiness distinguish process health from database/storage readiness.
- [ ] Structured logs provide useful correlation without credentials or private data.
- [ ] Metrics cover active sessions, authentication failures, transfer bytes/errors, active/expired writer stages, flush/publish latency and database errors.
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
- [ ] Upgrade and rollback instructions are tested from the preceding supported release.

## P2 — Performance and capacity

- [ ] Performance targets are stated for throughput, latency, concurrency, memory and database growth.
- [ ] Benchmarks cover small and large files, sequential and random I/O, sparse files, concurrent clients and sustained operation.
- [ ] Chunk size and write coalescing are tuned only from benchmark evidence.
- [ ] Capacity guidance covers database size, blob growth, staging volume and disk exhaustion.
- [ ] Soak testing demonstrates no leaks, unbounded growth or degraded correctness.

## Proposed supported deployment matrix

This is a target matrix, not a claim that production acceptance has passed.

| Deployment mode | Intended status | Required gate |
|---|---|---|
| Linux, one process, Couchbase Lite accounts + CompactFS filesystem volumes | Initial GA target | Storage, SFTP, recovery, backup/restore and package acceptance |
| Multiple server processes / replicas sharing storage | Deferred | Cross-process CBL transaction, lease and host-key coordination proof |
| Writable Linux FUSE | Experimental | Separate mounted-kernel and lifecycle acceptance |
| OCI container / Kubernetes single replica | Target | Image, persistence, probes, network and restore acceptance |
| Debian / RPM / Nix packages | Target by platform | Native dependency provisioning and clean-host install acceptance |

## Evidence ledger

The historical evidence rows from earlier commits have been retired because they do not validate the current CompactFS SFTP/FUSE architecture. The consolidated implementation is being completed on `workstream/storage-adapter`. Record the final full-suite results here only after the suite has completed against the consolidated commit; do not substitute earlier passing runs.

| Gate | Commit | Workflow run | Environment | Result |
|---|---|---|---|---|
| Core CI | Pending | Pending | GitHub-hosted Linux | Pending final consolidated validation |
| SFTP integration | Pending | Pending | GitHub-hosted Linux | Pending final consolidated validation |
| OpenSSH end-to-end | Pending | Pending | GitHub-hosted Linux | Pending final consolidated validation |
| Kernel-mounted FUSE | Pending | Pending | GitHub-hosted Linux with kernel FUSE | Pending final consolidated validation |
| Container persistence | Pending | Pending | GitHub-hosted Docker runner | Pending final consolidated validation |
| Kubernetes deployment validation | Pending | Pending | Kubernetes schema validation | Pending final consolidated validation |
| Kubernetes live backup/restore | Pending | Pending | Disposable kind cluster | Pending final consolidated validation |
| Debian package and migration utility | Pending | Pending | Clean Debian Bookworm environment | Pending final consolidated validation |

Production CSI/storage-class restore, target-host writable FUSE acceptance, and production-hardware capacity/soak testing remain external gates and must not be inferred from repository-hosted CI.

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, passing CI on the exact commit, and documentation of remaining limitations. A release tag is not a substitute for acceptance evidence.

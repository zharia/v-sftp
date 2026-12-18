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

Record commit, workflow run, test name, platform and result. A checkbox is complete only when the evidence covers the stated invariant on the exact commit being promoted. The latest implementation acceptance baseline is commit `097edf766796c61920d25db19c4dbdb822d98981` on `workstream/storage-adapter`. All eight repository-hosted acceptance workflows passed on that exact commit; it includes the unified Couchbase Lite account store, idempotent legacy importer, sparse-ID inventory, shared-blob batching and updated backup/restore path.

| Gate | Commit | CI run / test | Environment | Result |
|---|---|---|---|---|
| Current Core CI | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Core CI #50028102828](https://github.com/zharia/v-sftp/actions/runs/50028102828) | GitHub-hosted Linux; Couchbase Lite C 4.1.3 | Passed: unit tests, race check, vet, all-package compile and benchmark-harness compile. | |
| Current SFTP integration | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Integration #50028102723](https://github.com/zharia/v-sftp/actions/runs/50028102723) | GitHub-hosted Linux | Passed. | |
| Current OpenSSH/end-to-end acceptance | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [End-to-end #50028102813](https://github.com/zharia/v-sftp/actions/runs/50028102813) | GitHub-hosted Linux | Passed. | |
| Current kernel-mounted FUSE acceptance | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [FUSE #50028102709](https://github.com/zharia/v-sftp/actions/runs/50028102709) | GitHub-hosted Linux with kernel FUSE | Passed. | |
| Current container persistence and account restart | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Container #50028103010](https://github.com/zharia/v-sftp/actions/runs/50028103010) | GitHub-hosted Docker runner | Passed; creates an account and verifies it survives container restart. | |
| Current Kubernetes manifest validation | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Kubernetes validation #50028102774](https://github.com/zharia/v-sftp/actions/runs/50028102774) | Kubernetes schema validation | Passed; retired PostgreSQL overlay is no longer part of the deployment. | |
| Current live Kubernetes PVC backup/restore | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Live Kubernetes #50028102868](https://github.com/zharia/v-sftp/actions/runs/50028102868) | Disposable kind cluster | Passed; SFTP data in CompactFS, account records in Couchbase Lite and host identity survived cold PVC backup/restore. Production CSI/storage-class acceptance remains external. | |
| Current Debian package and migration utility | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Package validation #50028102801](https://github.com/zharia/v-sftp/actions/runs/50028102801) | Clean Debian Bookworm environment | Passed; server and importer binaries, native linkage and all manual pages validated. The migration help test also verifies that LEGACY_DB_DSN is not printed. | |
| Current paired SFTP/OpenSSH benchmark | `997bab821ce02a93e4450c445d3c699a2a3f8875` | [Benchmark batch #50028102782](https://github.com/zharia/v-sftp/actions/runs/50028102782) | GitHub-hosted Ubuntu 24.04; AMD EPYC 7763, Go 1.25.0, CBL 4.1.3 | Passed; raw artifact 17104575638 reviewed. Writer-open optimisation narrowed small-upload gaps; metadata and random-write latency remain the primary performance work. |
| Storage contract, persistence, recovery, process ownership and concurrency | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Core CI #49903326010](https://github.com/zharia/v-sftp/actions/runs/49903326010) | GitHub-hosted Linux; Couchbase Lite C 4.1.3 | Passed. Includes competing exclusive create, mkdir, rename destination and replacement-writer reservation tests; process-level shared database access remains unsupported and fenced. |
| SFTP integration and storage adapter behaviour | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Integration tests #49903325974](https://github.com/zharia/v-sftp/actions/runs/49903325974) | GitHub-hosted Linux; OpenSSH integration | Passed. |
| End-to-end SFTP protocol acceptance | `3dd99970f322ff74a23183e316d713cfa5d10484` | [End-to-end acceptance #49903326004](https://github.com/zharia/v-sftp/actions/runs/49903326004) | GitHub-hosted Linux | Passed. |
| Kernel-mounted FUSE lifecycle | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Kernel-mounted FUSE acceptance #49903326049](https://github.com/zharia/v-sftp/actions/runs/49903326049) | GitHub-hosted Linux with kernel FUSE | Passed. |
| Clean Debian package installation and package contents | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Package validation #49903325949](https://github.com/zharia/v-sftp/actions/runs/49903325949) | Clean Debian Bookworm environment | Passed. This does not establish RPM or Nix package support. |
| Hardened container and persistent-volume restart | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Container deployment acceptance #49903325985](https://github.com/zharia/v-sftp/actions/runs/49903325985) | GitHub-hosted Docker runner | Passed. |
| Kubernetes manifests and deployment configuration | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Kubernetes deployment validation #49903326048](https://github.com/zharia/v-sftp/actions/runs/49903326048) | Kubernetes schema and deployment validation | Passed. |
| Live Kubernetes PVC backup and restore | `3dd99970f322ff74a23183e316d713cfa5d10484` | [Kubernetes live deployment and backup/restore #49903326003](https://github.com/zharia/v-sftp/actions/runs/49903326003) | Disposable kind cluster | Passed. Validates the repository's single-PVC recovery workflow; it does not validate the production CSI driver, storage class, backup target or cluster policy. |
| Full SFTP and Couchbase Lite performance benchmark batch | `67abcd51774974393a3c09a97f1866338daae495` | [Benchmark batch #49900919453](https://github.com/zharia/v-sftp/actions/runs/49900919453) | Controlled GitHub-hosted benchmark runner | Passed on the recorded benchmark commit. Raw samples and environment metadata are retained in the workflow artifact. This is a baseline, not a production-hardware SLO or capacity certification. |
| Core CI (unit tests, vet, compile) | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Core CI #49905816812](https://github.com/zharia/v-sftp/actions/runs/49905816812) | GitHub-hosted Linux | Passed. |
| SFTP integration | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Integration tests #49905816840](https://github.com/zharia/v-sftp/actions/runs/49905816840) | GitHub-hosted Linux | Passed. |
| End-to-end / OpenSSH interoperability | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [End-to-end acceptance #49905817168](https://github.com/zharia/v-sftp/actions/runs/49905817168) | GitHub-hosted Linux | Passed. |
| Kernel-mounted FUSE lifecycle | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [FUSE acceptance #49905816781](https://github.com/zharia/v-sftp/actions/runs/49905816781) | GitHub-hosted Linux with kernel FUSE | Passed. |
| Container deployment and persistent-state restart | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Container acceptance #49905816868](https://github.com/zharia/v-sftp/actions/runs/49905816868) | GitHub-hosted Docker runner | Passed. |
| Kubernetes manifest/deployment validation | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Kubernetes validation #49905816907](https://github.com/zharia/v-sftp/actions/runs/49905816907) | Kubernetes schema and deployment validation | Passed. |
| Live Kubernetes PVC backup/restore | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Live Kubernetes acceptance #49905816843](https://github.com/zharia/v-sftp/actions/runs/49905816843) | Disposable kind cluster | Passed; production CSI/storage-class acceptance remains external. |
| Debian/package validation | `79851973a2206965d24bd9d5e3fd0433b3714eed` | [Package validation #49905816836](https://github.com/zharia/v-sftp/actions/runs/49905816836) | Clean package-validation runner | Passed. |
| Refreshed full SFTP/Couchbase Lite benchmark batch | `c523f4d30a0c091f4690cc96cbed3c5968e36edc` | [Benchmark batch #49907044061](https://github.com/zharia/v-sftp/actions/runs/49907044061) | GitHub-hosted Ubuntu 24.04 | Triggered after the eight acceptance workflows passed; result pending. Do not treat as passed until the run completes and its artifact is verified. |
| Production host / production Kubernetes CSI restore rehearsal | — | Not run | Intended production environment not connected to this workstream | Outstanding external acceptance; do not infer completion from kind. |
| Production-hardware performance, capacity and soak validation | — | Not run | Intended production hardware not available to CI | Outstanding external acceptance; no production SLO is asserted. |

All eight automated acceptance workflows and the paired SFTP/OpenSSH benchmark passed on commit `997bab821ce02a93e4450c445d3c699a2a3f8875`. The benchmark raw output and profiles are recorded in [BENCHMARKS.md](../BENCHMARKS.md). Production CSI/storage-class restore and production-hardware capacity/soak tests remain outstanding.

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, passing CI on the exact commit, and documentation of remaining limitations. A release tag is not a substitute for acceptance evidence.

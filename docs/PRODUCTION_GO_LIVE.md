# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** A checkbox is complete only when implementation, regression/acceptance evidence, and passing CI exist for the exact commit being promoted.

## Release decision

- [ ] Release and operational owners identified.
- [ ] Supported deployment profile documented: Linux, one v-sftp process, Couchbase Lite filesystem database, and SQLite or PostgreSQL account database.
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
- [ ] No filesystem payload bytes or host root paths are stored in SQL account records or ordinary payload files.

## P0 — Staged writes, durability and recovery

- [ ] Successful close atomically publishes complete file content and metadata.
- [ ] Sync persists recoverable staged state without publishing it.
- [ ] Abort never publishes.
- [ ] Failed close, process crash or disconnect never exposes a partial replacement.
- [ ] Recovery removes expired abandoned stages and reservations while preserving unexpired writers.
- [ ] Lease ownership is checked at every stage update and publication.
- [ ] Tests cover lease expiry for both new-file creation and replacement of an existing file.
- [ ] Cross-process lease fencing and recovery are proven before multiple server processes or replicas are supported.
- [ ] Couchbase Lite full-sync durability is retained unless measured results and documented guarantees justify a deliberate change.
- [ ] The exact durability boundary of Couchbase Lite transaction commit is documented and verified.

## P0 — Native dependency and persistence

- [ ] Couchbase Lite C version is pinned and installed by CI/package build.
- [ ] Release binaries are built with CGo enabled and linked against the supported native library.
- [ ] Runtime library availability is verified on a clean target host; package metadata or installation instructions provision it.
- [ ] The Couchbase Lite database directory and blob store are persisted together.
- [ ] Account SQL storage is configured and backed up separately from filesystem persistence.
- [ ] No SQL filesystem schema, backend selector, migration importer, host-directory fallback or legacy filesystem adapter remains.
- [ ] Backup/restore preserves Couchbase Lite documents and blobs as one consistent database state.
- [ ] Restore is tested together with the account database and SSH host identity.

## P0 — SFTP protocol and FUSE acceptance

- [ ] OpenSSH SFTP client acceptance covers upload, download, overwrite, append, random-offset writes, truncate, rename, remove, mkdir, rmdir, stat, list, permissions and timestamps.
- [ ] Tests cover interrupted transfers, reconnect, concurrent sessions, Unicode paths and large files.
- [ ] A second independent SFTP client is tested.
- [ ] SFTP and Linux FUSE use the same Couchbase Lite database and storage contract.
- [ ] FUSE tests cover create, read, write, flush/fsync, release, rename, unlink, truncate, sparse reads and restart recovery.
- [ ] FUSE ownership presentation and unsupported operations are documented.
- [ ] Writable FUSE receives separate approval; SFTP production readiness does not imply FUSE production readiness.

## P0 — SSH identity and authentication

- [ ] Host keys are created atomically, reject symlinks, are regular files and have restrictive permissions.
- [ ] Existing host identity survives restart, upgrade, package reinstall and Pod replacement.
- [ ] Host-key backup, restore, replacement and rotation are documented and tested.
- [ ] Password and public-key authentication cover valid, invalid, disabled and malformed credentials.
- [ ] Authentication failures do not reveal whether a username exists or which credential check failed.
- [ ] Connection, authentication-attempt and concurrent-session limits are tested.
- [ ] Passwords, private keys, credentials, connection strings and file contents never enter logs.

## P0 — Deployment

- [ ] OCI image builds reproducibly for every claimed architecture and is published with immutable tags, provenance and an SBOM.
- [ ] Runtime image runs non-root, drops capabilities, prevents privilege escalation and uses a read-only root filesystem.
- [ ] Couchbase Lite state, SQL account database, host key and logs persist across container/Pod replacement.
- [ ] SIGTERM stops new sessions and gives active handlers a bounded shutdown window.
- [ ] Startup, liveness and readiness probes are tested against dependency failures.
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
- [ ] Restore is tested into a clean environment, including users, permissions, filesystem metadata, blobs and host identity.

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
| Linux, one process, Couchbase Lite filesystem + SQLite accounts | Initial GA target | Storage, SFTP, recovery, backup/restore and package acceptance |
| Linux, one process, Couchbase Lite filesystem + PostgreSQL accounts | Target | Account database and recovery acceptance |
| Multiple server processes / replicas sharing storage | Deferred | Cross-process CBL transaction, lease and host-key coordination proof |
| Writable Linux FUSE | Experimental | Separate mounted-kernel and lifecycle acceptance |
| OCI container / Kubernetes single replica | Target | Image, persistence, probes, network and restore acceptance |
| Debian / RPM / Nix packages | Target by platform | Native dependency provisioning and clean-host install acceptance |

## Evidence ledger

Record commit, workflow run, test name, platform and result. A checkbox without reproducible evidence is not complete.

| Gate | Commit | CI run / test | Environment | Result |
|---|---|---|---|---|
| Virtual path confinement and account isolation | ce58d61e26f6a6d050f472a5ff167d8927ef2617 | Core CI #49870598398; `TestFilesystemAccountIsolation`, `TestFilesystemRejectsTraversalAndPreservesUnicodeNames` | Ubuntu 24.04; Couchbase Lite C 4.1.3 | Unit acceptance passed; broader protocol-level adversarial path coverage remains open |
| Stable reader and namespace semantics | ce58d61e26f6a6d050f472a5ff167d8927ef2617 | Core CI #49870598398; storage contract suite | Ubuntu 24.04; Couchbase Lite C 4.1.3 | Passed in storage contract tests; concurrency/operational soak remains open |
| Single-process database ownership | f3f6e771d1813fdde76b14fd63a659e64e6e9659 | Separate-process lock test in Core CI #49870510861 (earlier identical native setup) | Ubuntu 24.04 | Passed; multiple server processes sharing one DB remain explicitly unsupported |
| Atomic publication / staged recovery / backup copy | ce58d61e26f6a6d050f472a5ff167d8927ef2617 | Integration #49870598469 and Core #49870598398; database-directory backup/restore test | Ubuntu 24.04; Couchbase Lite C 4.1.3 | Storage recovery and document/blob copy-restore passed; full account DB + host-key + off-host restore rehearsal remains open |
| Native dependency / clean package install | ce58d61e26f6a6d050f472a5ff167d8927ef2617 | Package validation #49870598416 | Ubuntu 24.04 builder; clean Debian Bookworm container | Passed; RPM/Nix and other target distributions remain unvalidated |
| SFTP protocol and OpenSSH interoperability | ce58d61e26f6a6d050f472a5ff167d8927ef2617 | Integration #49870598469; End-to-end #49870598435 | Ubuntu 24.04; OpenSSH client | Passed; broader multi-client/concurrency soak remains open |
| Kernel-mounted FUSE lifecycle | 5959a04e4d1a99f7e68ebe4fa67e220858020e94 | Kernel FUSE acceptance #49868677574 | Ubuntu 24.04 with /dev/fuse | Passed: mount, file operations, fsync, sparse/truncate, rename/unlink, recovery and remount persistence |
| Container persistence and restart | 750308d2b5b42db08c2d27cf19e569fafb13bc72 | Container acceptance #49868527085 | Ubuntu 24.04 Docker runner | Passed: hardened non-root image and persistent host-key/database state across restart |
| Kubernetes manifest and image validation | 3f880428469f027f404aebe0d80b6bc0184b0924 | Kubernetes validation #49868914881 | Kustomize and Kubernetes schema validation | Passed; live-cluster install/upgrade/rollback rehearsal remains open |
| Full SFTP performance baseline | — | Deferred manual benchmark workflow | Controlled runner/environment to be recorded | Not run; run only after outstanding correctness and operational gates close |

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, passing CI on the exact commit, and documentation of remaining limitations. A release tag is not a substitute for acceptance evidence.

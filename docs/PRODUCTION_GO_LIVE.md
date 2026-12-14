# Production Go-Live Checklist

**Current release posture: NOT APPROVED FOR PRODUCTION.** This is the operational release gate, not a feature wish-list. A checkbox is complete only when the implementation, regression/acceptance test, and passing CI evidence exist for the exact commit being promoted.

## Release decision

- [ ] Release owner and operational owner identified.
- [ ] Supported deployment profile selected: filesystem, SQLite, or PostgreSQL.
- [ ] Supported and unsupported combinations documented.
- [ ] Every P0 gate below closed with reproducible evidence.
- [ ] Applicable P1 gates closed, or an explicit exception approved and documented.
- [ ] Release candidate installed from clean state and upgraded from the previous supported version.
- [ ] Backup and restore rehearsal completed using representative data.
- [ ] Security and dependency reviews completed.
- [ ] Release notes, checksums, signatures, SBOM, and rollback instructions published.
- [ ] Go-live approval recorded.

## P0 — Security and data integrity

### Filesystem confinement

- [ ] Every filesystem operation is rooted beneath the configured base directory. No operation can escape through traversal, absolute paths, symlinks, rename races, or cross-account roots.
- [ ] Symlink behaviour is documented, including contained relative links and rejected escapes.
- [ ] Tests cover read, write, append, truncate, stat, list, mkdir, rename, remove, chmod, and timestamp operations through adversarial paths.
- [ ] Race tests exercise symlink replacement and directory rename during operations.
- [ ] Confinement tests run on every supported OS and architecture.
- [ ] Filesystem acceptance is reviewed separately from database and FUSE acceptance.

### SSH host identity and authentication

- [ ] Host keys are created atomically, reject symlinks, are regular files, and have restrictive permissions.
- [ ] Concurrent starts cannot replace or diverge the host identity.
- [ ] Existing host keys survive restart, upgrade, package reinstall, and service restart.
- [ ] Host-key backup, recovery, replacement, and planned rotation are documented and tested.
- [ ] Password and public-key authentication cover valid, invalid, disabled, malformed, and boundary cases.
- [ ] Authentication failures do not disclose whether a username exists or which credential check failed.
- [ ] Connection, authentication-attempt, and concurrent-session limits are configured and tested.
- [ ] Per-source and per-account throttling, or an explicitly documented upstream control, is in place.
- [ ] Passwords, private keys, credentials, connection strings, and file contents never enter logs.

### Database writer leases and staging

- [ ] A live writer cannot silently lose its lease after a transient database error.
- [ ] Lease renewal verifies exactly one expected row was renewed; zero affected rows means lease loss.
- [ ] A writer that loses ownership cannot flush, publish, or delete another writer's staging data.
- [ ] Lease expiry and staging reclamation are atomic and race-safe across independent processes and database connections.
- [ ] Lease ownership is fenced at publication time inside the publication transaction.
- [ ] Tests cover renewal versus reaping, reaper versus flush, lease loss during database outage, process pause beyond expiry, and restart.
- [ ] Tests prove active writer staging data is never reclaimed.
- [ ] Abandoned staging is eventually reclaimed without deleting live writer data.
- [ ] Multi-instance support is not advertised until PostgreSQL tests pass with independent processes.

### Atomic publication and recovery

- [ ] Successful close publishes a complete file atomically.
- [ ] Disconnect or failed close never exposes an incomplete replacement as complete.
- [ ] Failure injection covers chunk flush, metadata update, chunk copy, cleanup, commit, and connection loss.
- [ ] Crash recovery leaves either the previous complete file or the new complete file, never a hybrid.
- [ ] Simultaneous overwrite, append, random-offset write, truncate, rename, and delete have deterministic documented conflict semantics.
- [ ] Open readers retain the documented file identity across replacement and rename.
- [ ] SQLite and PostgreSQL pass the same storage contract suite.

### Schema and migration safety

- [ ] Schema version is explicit; migrations are ordered, observable, and repeatable where appropriate.
- [ ] Upgrade tests cover every supported prior schema, including legacy inline-BLOB data.
- [ ] Concurrent startup cannot corrupt or partially apply migrations.
- [ ] Migration failure leaves the database recoverable and does not start against a partial schema.
- [ ] Migration runtime and temporary storage growth are measured on representative data.
- [ ] Downgrade policy is explicit; destructive reverse migrations are not implied.

## P0 — Container and Kubernetes deployment

- [ ] Container image builds reproducibly for every supported architecture and is published with immutable tags, provenance, and an SBOM.\n- [ ] Published GHCR package visibility is intentional; private-package deployments have a tested least-privilege imagePullSecret or equivalent workload identity.
- [ ] Runtime image runs non-root with a read-only root filesystem, dropped capabilities, and no service-account token.
- [ ] SSH host identity and all selected storage state survive Pod replacement and node rescheduling.
- [ ] SIGTERM stops new sessions and gives active SFTP handlers a bounded shutdown window; forced termination behaviour is tested.
- [ ] Startup, liveness, and readiness probes are verified against the actual Pod network namespace and dependency failure modes.
- [ ] PVC restore and host-key recovery are rehearsed; storage class, access mode, capacity, and expansion policy are documented.
- [ ] Network exposure and NetworkPolicies restrict SFTP and database paths; the health listener is not externally exposed.
- [ ] Kubernetes manifests pass schema validation and a live-cluster install/upgrade/rollback acceptance run.\n- [ ] A clean namespace can pull the intended immutable image and start without relying on a developer's cached image.
- [ ] Horizontal scaling remains disabled until cross-process PostgreSQL lease/reaper/recovery and shared SSH host-key coordination pass acceptance.

## P0 — SFTP protocol acceptance

- [ ] OpenSSH sftp acceptance suite passes against the release candidate.
- [ ] At least one widely used GUI client (WinSCP or FileZilla) is tested.
- [ ] An independent library client, such as Paramiko, passes the protocol contract suite.
- [ ] Tests cover upload, download, overwrite, append, random-offset writes, truncation, rename, remove, mkdir, rmdir, stat, list, permissions, and timestamps.
- [ ] Tests cover Unicode names, spaces, long names, unusual valid characters, and large files.
- [ ] Tests cover interrupted transfer, reconnect, concurrent sessions, and disconnect during upload.
- [ ] Unsupported protocol extensions and permission semantics are documented.

## P1 — Operations and recoverability

### Service lifecycle

- [ ] Startup validates configuration and fails with actionable errors before accepting connections.
- [ ] Graceful shutdown stops accepting sessions, drains or terminates sessions within a bounded deadline, and handles active writers safely.
- [ ] systemd start, stop, restart, upgrade, and failure-restart behaviour are tested.
- [ ] Service runs as a dedicated unprivileged account with least-privilege access.
- [ ] File descriptor, memory, connection, upload-size, and staging limits are defined and tested.

### Health, logs, and observability

- [x] Liveness and readiness distinguish process health from database/storage readiness; endpoints are covered by unit tests and exercised in CI.
- [ ] Structured logs provide useful correlation context without credentials or private data.
- [ ] Metrics cover active sessions, authentication failures, transfer bytes/errors, active writers, staging age/volume, lease renewal failures, database pool health, and publication latency.
- [ ] Alerts cover service unavailability, database errors, staging growth, lease loss, and disk exhaustion.
- [ ] Operators can inspect effective configuration without exposing secrets.

### Backup, restore, and disaster recovery

- [ ] SQLite backup uses a consistent mechanism and accounts for WAL files.
- [ ] PostgreSQL backup and recovery procedures are documented.
- [ ] Restore is tested into a clean environment, including users, permissions, metadata, chunks, and host identity.
- [ ] Backup retention, encryption, off-host storage, and access control are defined.
- [ ] Recovery point objective and recovery time objective are stated and demonstrated.
- [ ] In-progress upload recovery and expiry behaviour are documented.

### Packaging and upgrades

- [ ] Debian clean install, upgrade, service restart, and removal are tested.
- [ ] RPM clean install, upgrade, service restart, and removal are tested.
- [ ] Uninstall preserves user data, configuration, databases, and host keys unless explicit purge is requested.
- [ ] Nix package builds on supported architectures.
- [ ] NixOS module is tested in a VM, including service start, secret handling, restart, and persistent state.
- [ ] Release archives run on every claimed OS and architecture.
- [ ] Package ownership, permissions, service hardening, and directory creation are verified.
- [ ] Upgrade and rollback instructions are tested from the preceding supported release.

## P1 — FUSE readiness (separate approval)

SFTP production readiness does not automatically approve writable FUSE.

The adapter now implements staged reads/writes, append, truncate/extend, metadata updates, atomic rename/replacement, exclusive-create reservations, account/mode checks, and orderly unmount. Automated tests cover the database contract and node operations on SQLite and PostgreSQL. The remaining checks below are deployment-level acceptance; writable FUSE is not yet approved for production.

- [ ] Append serialization and stale-writer conflicts are defined across processes.
- [ ] Crash, forced unmount, unmount with open writers, and failed release/publication are tested.
- [ ] SFTP and FUSE concurrent access is tested.
- [ ] Lease expiry and recovery are tested while a FUSE writer is active.
- [ ] Permission and ownership presentation is documented and tested.
- [ ] Large files, sparse writes, random-offset writes, and mount restart are accepted.
- [ ] Writable FUSE remains explicitly experimental until every item is closed.

## P2 — Performance and capacity

- [ ] Performance targets are stated for throughput, latency, concurrency, memory, and database growth.
- [ ] Benchmarks cover small and large files, concurrent transfers, directory listings, mixed read/write load, and sustained operation.
- [ ] SQLite durability settings are measured and documented; durability is not weakened to improve benchmark scores.
- [ ] PostgreSQL pool sizing and contention are measured.
- [ ] Capacity guidance covers database size, chunk count, staging volume, disk growth, and retention.
- [ ] Soak testing demonstrates no leaks, unbounded growth, or degraded correctness.

## Release candidate and go-live

- [ ] Required CI workflows pass on the exact release-candidate commit.
- [ ] Security and dependency scans have no unresolved release-blocking findings.
- [ ] SBOM is generated and attached to the release.
- [ ] Release artifacts have SHA-256 checksums and verifiable signatures/provenance.
- [ ] Clean-install and upgrade acceptance pass on the release candidate.
- [ ] Backup/restore rehearsal passes.
- [ ] Operator runbook covers configuration, deployment, monitoring, backup, restore, incident response, upgrade, rollback, and host-key recovery.
- [ ] Support window, security reporting channel, and vulnerability response process are published.
- [ ] Release owner signs off on the supported deployment matrix.

## Proposed supported deployment matrix

This is a target matrix, not a claim that production acceptance has passed.

| Deployment mode | Intended status | Required gate |
|---|---|---|
| Linux + host filesystem | GA target | Confinement and SFTP acceptance |
| Linux + SQLite | GA target | Lease, recovery, migration, SQLite contract |
| Linux + PostgreSQL, single instance | GA target | PostgreSQL contract and recovery |
| PostgreSQL, multiple instances | Deferred | Cross-process lease fencing and concurrency proof |
| Writable database FUSE | Experimental | Separate FUSE acceptance checklist |
| Debian / RPM | GA target | Install, upgrade, service, removal |
| Nix package | GA target | Reproducible package builds |
| OCI container | Target | Image, security, upgrade, provenance and SBOM acceptance |
| Kubernetes, single replica | Target | Pod lifecycle, persistent-volume, probe, network and restore acceptance |
| Kubernetes, multiple replicas | Deferred | Cross-process PostgreSQL fencing and shared host-key coordination |
| NixOS module | GA target | VM integration acceptance |
| macOS / Windows archives | Distribution target only | Platform-specific protocol and filesystem acceptance |

## Evidence ledger

Record commit, workflow run, test name, platform/database version, and result. A checkbox without reproducible evidence is not complete.

| Gate | Commit | CI run / test | Environment | Result |
|---|---|---|---|---|
| Filesystem confinement | — | — | — | Open |
| Host-key lifecycle | — | — | — | Implemented; exact-head CI pending |
| Writer lease fencing | — | — | — | Open |
| Atomic publication / crash recovery | — | — | — | Open |
| SQLite contract | — | — | — | Open |
| PostgreSQL contract | — | — | — | Open |
| OpenSSH acceptance | — | — | — | Open |
| GUI / independent client acceptance | — | — | — | Open |
| Packaging / upgrade acceptance | — | — | — | Open |
| Backup / restore rehearsal | — | — | — | Open |

## Change-control rule

Do not mark a gate complete because code exists or a unit test passes. Require a stated invariant and failure model, a regression test that would fail if the invariant broke, a passing CI run on the exact commit being promoted, and documentation of remaining limitations.

Promote development to main only after applicable gates pass. A release tag is not a substitute for acceptance evidence.

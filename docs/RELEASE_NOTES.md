# Release Notes

## Unreleased — workstream/storage-adapter

This is a release-candidate summary for the current Linux amd64 implementation. No semantic version or release tag has been assigned. The project is **not approved for production distribution** until the external gates listed below are completed or formally risk-accepted.

### Included

- SSH/SFTP service with password and public-key authentication, isolated per-account virtual roots, permission enforcement and OpenSSH interoperability.
- CompactFS-backed per-account filesystem namespaces with staged writes, atomic publication, stable reader snapshots, sparse-file support, crash recovery and fsync-bounded durability.
- Couchbase Lite account/authentication persistence and a shared single-process ownership lock protecting the account database and filesystem roots.
- Bounded SSH admission (256 global connections; eight authenticated sessions per account by default), per-source/account authentication throttling and redacted authentication/session diagnostics.
- Graceful SIGTERM/SIGINT handling with readiness withdrawal, bounded connection drain and storage close only after session handlers exit.
- Recipient-encrypted cold backup, checksum verification, decryption and full restore; interrupted-restore handling preserves the previous live data tree.
- Linux amd64 Debian package and OCI container, non-root runtime, persistent storage, systemd hardening and startup validation of the CompactFS descriptor budget.
- Health/readiness endpoints, private Prometheus metrics, alert-rule templates, operational diagnostics and recovery documentation.

### Durability and recovery contract

An SFTP WRITE acknowledgement alone is not a durability promise. `Writer.Sync` and successful `Writer.Close` persist dirty chunks to fsynced local raw writeback; successful Close also synchronises the bbolt namespace commit. `Engine.SyncBackend` additionally drains immutable objects. Survival across host power loss depends on the host filesystem and storage device honouring fsync. No unconditional hardware power-loss guarantee is made.

Backups are cold snapshots and require the service to be quiesced. The backup must include the account store, CompactFS data and SSH host identity. The age recipient/private key, off-host destination, retention, access controls, RPO and RTO remain operator-owned.

### Supported deployment profile

- Linux amd64.
- One v-sftp process and one writable service instance.
- Debian Bookworm package and Ubuntu 24.04-based OCI image.
- One persistent data volume containing Couchbase Lite state, CompactFS volumes and SSH host identity.
- Kubernetes single replica with `Recreate` strategy; shared writable multi-replica storage is unsupported.

Writable FUSE remains separately gated and is not part of SFTP GA. RPM, Nix/NixOS, Windows, macOS, non-amd64 and shared-writable multi-replica deployments are unsupported.

### Repository acceptance

- Core CI: [#50335816779](https://github.com/zharia/v-sftp/actions/runs/50335816779)
- SFTP lifecycle, encrypted backup/restore and interrupted-restore acceptance: [#50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929)
- OpenSSH interoperability: [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933)
- Kernel-mounted FUSE lifecycle (repository runner only): [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865)
- Storage benchmark and 32-volume resource envelope: [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531)
- Kubernetes schema and live disposable-kind PVC restore: [#50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115), [#50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088)
- Debian package lifecycle and systemd descriptor-limit validation: [#50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214)
- Go vulnerability/licence inventory: [#50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244)
- Container reproducibility-scope, SBOM, provenance, non-root persistence and fail-closed Ubuntu High-severity scan: [#50354818715](https://github.com/zharia/v-sftp/actions/runs/50354818715)

These runs establish repository-hosted acceptance, not production approval.

### Remaining release gates

1. Provision and escrow the age recipient identity; select protected off-host backup storage and approve retention, access controls, RPO and RTO.
2. Obtain written Couchbase Lite C Community binary distribution clearance or appropriate commercial rights before distributing the bundled runtime image outside the permitted licence scope.
3. Complete an independent third-party security review, including manual applicability review of the NVD High/Critical cross-references recorded in [the dependency/security review](DEPENDENCY_SECURITY_REVIEW.md).
4. Validate restore, network policy, secrets and capacity/expansion on the actual production Kubernetes CSI/storage class and topology.
5. Run sustained capacity/soak acceptance on representative production hardware and storage.
6. Select and approve a semantic version, then publish immutable image/package assets, checksums, SBOMs, provenance and release notes.

Preceding-release rollback rehearsal/tooling and full OCI layer/config byte-for-byte reproducibility are optional future features, not current release requirements. Backup integrity, cold restore and interrupted-restore safety remain mandatory.

See the [engineering audit](WORKSTREAM_AUDIT.md), [production go-live checklist](PRODUCTION_GO_LIVE.md), [backup/restore procedure](BACKUP_RESTORE.md) and [operations runbook](OPERATIONS_TROUBLESHOOTING.md).


## Current validation reconciliation — 18 December 2026

The final workstream validation batch supersedes the historical run references earlier in this draft. The canonical run table is maintained in [the current status register](workstreams/storage-adapter-status.md). All nine validation areas passed: core/race/vet/build, SFTP integration and recovery, Debian package, Go security/licence audit, Kubernetes schema, live Kubernetes PVC restore, kernel-mounted FUSE, durability-aligned SFTP throughput harness and hardened container acceptance. The throughput harness completed with a noisy sample and is not a performance gate. Repository acceptance does not close legal distribution, independent security, off-host backup governance, production CSI/target-hardware or release-owner approval gates.

The latest benchmark harness requests OpenSSH `fsync@openssh.com` before closing its baseline file, while v-sftp successful close performs durable staged publication. This improves file-data durability comparability but does not fully equate parent-directory namespace durability. No universal performance advantage is claimed.

# Production Go-Live Checklist

**Current decision: NOT APPROVED FOR PRODUCTION DISTRIBUTION.** Repository implementation and automated acceptance are complete for the supported Linux amd64, single-process SFTP profile. External legal, independent security, operator-governance and target-environment gates remain open. The current CI evidence is maintained in [the canonical workstream status register](workstreams/storage-adapter-status.md); this checklist is authoritative for release approval.

## Supported deployment profile

- Linux amd64.
- One v-sftp process and one writable service instance.
- One persistent data volume containing the Couchbase Lite C account database, all CompactFS account volumes and the SSH host key.
- Couchbase Lite C 4.1.3 for account/authentication records only; CompactFS for filesystem metadata and content.
- Kubernetes single replica with `Recreate` strategy. Shared writable multi-replica storage is unsupported.
- Standalone FUSE and SFTP daemon are mutually exclusive owners. Writable FUSE is optional and separately gated; it is not an SFTP GA prerequisite.

## Release decision

- [ ] Release and operational owners are identified.
- [ ] Written Couchbase Lite Community binary distribution clearance or appropriate commercial redistribution rights are obtained.
- [ ] Independent third-party security review is complete and residual risks are formally accepted.
- [ ] Age identity is provisioned and escrowed; off-host backup destination, access policy, retention, RPO and RTO are approved.
- [ ] Production CSI/storage-class restore rehearsal and target network policy/secrets integration are complete.
- [ ] Representative target-hardware capacity/soak and actual service-manager lifecycle rehearsal are complete.
- [ ] Approved semantic version/tag selected; immutable image/package assets, checksums, SBOM and provenance published.
- [ ] Final go-live and distribution approval recorded.

## Repository acceptance already completed

The final validation batch is recorded in the [status register](workstreams/storage-adapter-status.md). It reports PASS for:

- Core unit tests, race checks, vet, compilation and benchmark harness compilation.
- SFTP protocol, disconnect, encrypted backup and interrupted-restore integration.
- Debian package and manual-page validation.
- Go vulnerability and dependency licence audit.
- Kubernetes schema/deployment validation and live disposable-kind PVC cold backup/restore.
- Kernel-mounted writable FUSE functional acceptance on the repository runner.
- Durability-aligned SFTP/OpenSSH throughput harness (completed; noisy sample, not a performance gate).
- Container acceptance: non-root persistent restart, SBOM, dependency scan, provenance and deterministic application payload checks.

Repository acceptance is not target-host certification. The final run IDs, including the latest FUSE acceptance and exact evidence links, are in the status register; historical IDs elsewhere in the repository must not supersede that register.

## External release-owner gates

### Legal distribution

The container/package build includes the Couchbase Lite C Community runtime. The Go module licence inventory does not cover that native binary. Obtain written confirmation that the intended internal/external distribution is permitted or obtain the appropriate commercial rights. Do not distribute the bundled image/package externally before this is resolved. See [dependency and security review](DEPENDENCY_SECURITY_REVIEW.md).

### Independent security and risk acceptance

CI includes Go reachability scanning, Go dependency licence inventory, SBOM generation and container scanning. The Ubuntu High-severity Grype gate passed, but NVD High/Critical cross-references remain listed for manual applicability review. The automated scan is not an independent security audit and does not establish exploitability or vendor assurance for Couchbase Lite. Obtain third-party review and record risk acceptance.

### Backup governance

The repository implements cold backup/restore, optional age encryption, checksum verification and interrupted-restore safeguards. The organisation must provision and escrow the age identity, select protected off-host storage, define access controls and retention, and approve RPO/RTO. A local encrypted archive is not an off-host backup.

### Production infrastructure

Repeat the cold restore on the actual CSI/storage class and topology. Validate PVC access mode, capacity/expansion, network policy, secret integration, service account, monitoring ACLs and actual target hardware. Run sustained capacity/soak testing and rehearse PID-1-managed systemd or the chosen supervisor's start/stop/restart/failure-restart behaviour.

### Optional writable FUSE approval

The repository kernel-mounted test exercises actual VFS operations, including fsync-before-release visibility and atomic publication on release. If FUSE is to be enabled in production, repeat acceptance on the target kernel, FUSE helper, service identity, mount options and host security policy. This is separate from SFTP GA.

## Explicit scope exclusions

- Preceding-release rollback rehearsal/tooling is a future feature only and is not a current release requirement.
- Full OCI image config/layer byte-for-byte reproducibility is optional. The supported evidence is deterministic application executables, critical service-directory metadata, SBOM and provenance.
- Multi-process/multi-replica shared writable storage is unsupported.
- RPM, Nix/NixOS, non-Linux and non-amd64 release targets are unsupported.
- Formal production throughput/latency SLOs require target-hardware evidence and owner approval.

## Durability boundary

An SFTP WRITE acknowledgement alone is not a durability promise. Writer Sync persists recoverable staged state without publishing the namespace entry; successful Close persists dirty chunks and synchronises the namespace publication. Engine SyncBackend additionally drains immutable objects. Survival across power loss depends on the host filesystem and storage device honouring fsync. No unconditional hardware power-loss guarantee is made.

## Related operational documents

- [Canonical implementation and CI status](workstreams/storage-adapter-status.md)
- [Dependency/security review](DEPENDENCY_SECURITY_REVIEW.md)
- [Backup/restore runbook](BACKUP_RESTORE.md)
- [Operations troubleshooting](OPERATIONS_TROUBLESHOOTING.md)
- [Packaging and release procedure](PACKAGING.md)
- [Kubernetes deployment guide](../deploy/kubernetes/README.md)

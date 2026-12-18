# v-sftp Roadmap

**Last reconciled:** 18 December 2026  
**Current release posture:** repository implementation and automated acceptance are complete for the supported Linux amd64, single-process SFTP scope. The project is **not approved for production distribution** while external legal, security, operator and target-environment gates remain open.

## Current architecture decision

- CompactFS is the standard filesystem engine for SFTP and Linux FUSE.
- Couchbase Lite C 4.1.3 is retained solely for account/authentication records.
- Each account has an isolated CompactFS volume. SFTP and standalone FUSE share the same volume layout but are mutually exclusive process owners.
- Production provisioning starts with a clean account store and empty CompactFS root. Legacy import utilities are optional, non-production tooling and are not a release prerequisite.
- The supported profile is Linux amd64, one v-sftp process, one persistent data volume and one writable service instance.

## Completed repository work

- CompactFS storage adapter, per-account volume manager and staged atomic publication.
- Stable reader snapshots, sparse files, random-offset writes, append/truncate and namespace lifecycle.
- SFTP protocol integration and OpenSSH interoperability.
- Linux kernel-mounted FUSE functional acceptance, including fsync-before-release visibility and release publication.
- Daemon-owned account administration through CLI, TUI, local Unix-socket protocol and stdio MCP adapter.
- Cold backup/restore, optional age encryption, checksums and interrupted-restore preservation.
- Non-root OCI runtime, Debian package, systemd hardening, Kubernetes single-replica manifests, health probes and private Prometheus metrics.
- Descriptor/resource envelope validation, dependency scanning, SBOM and provenance generation.
- Documentation, operational runbooks and benchmark methodology.

The exact acceptance evidence is maintained in the [canonical workstream status](docs/workstreams/storage-adapter-status.md). Do not copy historical workflow IDs into new summaries; use the latest final-batch table there.

## Remaining release gates

These are not missing repository implementation tasks and cannot be certified by GitHub-hosted CI alone:

1. Obtain written Couchbase Lite Community binary distribution clearance or the appropriate commercial redistribution rights.
2. Complete independent third-party security review and record release-owner risk acceptance, including manual applicability review of NVD High/Critical cross-references in [the dependency/security review](docs/DEPENDENCY_SECURITY_REVIEW.md).
3. Provision and escrow the age backup identity; approve off-host destination, access controls, retention, RPO and RTO.
4. Rehearse restore on the production CSI/storage class and topology; validate network policy, secrets, capacity and expansion.
5. Run representative target-hardware capacity and soak testing; rehearse actual systemd lifecycle where applicable.
6. Select an approved semantic version/tag, publish immutable package/image assets with checksums, SBOM and provenance, and record go-live approval.
7. If writable FUSE is required, separately accept it on the target kernel/helper/service identity/mount policy. This is not an SFTP GA blocker.

## Explicitly deferred

- Preceding-release rollback rehearsal/tooling: future feature only, not a current release requirement.
- Full OCI image config/layer byte-for-byte reproducibility: optional; deterministic application executables, critical service-directory metadata, SBOM and provenance are the supported evidence.
- Multi-process or multi-replica shared writable CompactFS volumes.
- Concurrent daemon and standalone FUSE ownership.
- Idle-volume eviction pending a safe session-scoped lease design.
- Formal production throughput/latency SLOs pending target-hardware measurements and owner approval.
- RPM, Nix/NixOS distribution, non-Linux and non-amd64 release targets.

## Performance posture

Performance results are workload-dependent. The latest durability-aligned paired SFTP/OpenSSH run completed, but its sample was noisy and is not a performance acceptance gate. It aligns file-data durability by requesting OpenSSH fsync before close; it does not fully equate parent-directory namespace durability. Do not claim universal throughput superiority. Consult [BENCHMARKS.md](BENCHMARKS.md), section 27, and the [performance architecture audit](docs/PERFORMANCE_ARCHITECTURE_AUDIT.md).

## Source of truth

- [Current implementation and CI status](docs/workstreams/storage-adapter-status.md)
- [Engineering audit index](docs/WORKSTREAM_AUDIT.md)
- [Production go-live decision checklist](docs/PRODUCTION_GO_LIVE.md)
- [Unreleased release notes](docs/RELEASE_NOTES.md)

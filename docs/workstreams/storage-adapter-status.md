# Storage Adapter Workstream — Current Status

**Last reconciled:** 18 December 2026  
**Branch:** `workstream/storage-adapter`  
**Status:** repository implementation and automated acceptance complete for the supported Linux amd64, single-process SFTP scope. **Not approved for production distribution.**

This document is the canonical current-state register. Other documents should link here rather than duplicate changing workflow IDs or chronology.

## Executive finding

The production filesystem data path is CompactFS. Couchbase Lite C 4.1.3 remains the account/authentication store only. Each account has an isolated CompactFS volume. SFTP and Linux FUSE share the same volume layout, but one process owns the database and volumes at a time.

Repository-owned implementation and the final automated validation batch are complete. This is not production approval: legal distribution clearance, independent security review, backup governance, production CSI/target-host rehearsal and release-owner sign-off remain open.

## Implemented and repository-validated

- CompactFS adapter and daemon-lifetime per-account volume manager.
- Staged file writes with atomic publication on successful close, stable reader snapshots, sparse-file support, random-offset writes, append/truncate and recovery.
- Directory metadata updates serialized against mutations and shutdown; post-close updates return `os.ErrClosed`.
- Staged creation path uses the final initial mode and opens the created inode directly where supported; regression tests cover mode and preserve/append behaviour.
- Bounded resource envelope, startup file-descriptor budget validation and packaged systemd `LimitNOFILE=65536`.
- SFTP protocol integration and OpenSSH client interoperability.
- Daemon-owned account administration via CLI, optional TUI, local Unix-socket protocol and stdio MCP adapter.
- Cold backup/restore with optional age encryption, checksum verification, full-tree staging and interrupted-restore preservation.
- Debian package, hardened non-root OCI runtime, Kubernetes single-replica profile, probes, metrics and alert templates.
- Linux kernel-mounted FUSE functional acceptance, including the fsync-before-release publication boundary.
- Documentation and benchmark harness updates.

## Final validation evidence — 18 December 2026

All nine validation areas completed successfully on the final workstream validation batch:

| Validation | Run | Result |
|---|---:|---|
| Core unit tests, race checks, vet, compilation and benchmark harness compilation | [#50385638123](https://github.com/zharia/v-sftp/actions/runs/50385638123) | PASS |
| SFTP protocol, disconnect, backup and interrupted-restore integration | [#50385638327](https://github.com/zharia/v-sftp/actions/runs/50385638327) | PASS |
| Debian package and manual-page validation | [#50385638131](https://github.com/zharia/v-sftp/actions/runs/50385638131) | PASS |
| Go vulnerability and dependency licence audit | [#50385638087](https://github.com/zharia/v-sftp/actions/runs/50385638087) | PASS |
| Kubernetes schema/deployment validation | [#50385638090](https://github.com/zharia/v-sftp/actions/runs/50385638090) | PASS |
| Live Kubernetes deployment and PVC cold backup/restore | [#50385638028](https://github.com/zharia/v-sftp/actions/runs/50385638028) | PASS |
| Kernel-mounted writable FUSE | [#50385077754](https://github.com/zharia/v-sftp/actions/runs/50385077754) | PASS |
| Durability-aligned SFTP/OpenSSH throughput benchmark | [#50385654210](https://github.com/zharia/v-sftp/actions/runs/50385654210) | PASS — noisy sample; not a performance gate |
| Container reproducibility scope, SBOM, dependency scan, provenance and hardened persistent restart | [#50385638043](https://github.com/zharia/v-sftp/actions/runs/50385638043) | PASS |

The strengthened FUSE publication-boundary assertion also passed in [kernel acceptance #50370194254](https://github.com/zharia/v-sftp/actions/runs/50370194254). Repository-level FUSE qualification does not certify the target production kernel, helper, service identity, mount options or host security policy.

## Performance disposition

The sequential-read cache experiment was removed because it did not produce a repeatable improvement and introduced additional per-handle state/locking. The production reader retains direct `ReadAt`.

The staged-create fast path removes redundant namespace work without changing publication semantics.

The paired SFTP throughput harness now requests OpenSSH's `fsync@openssh.com` extension before closing the external baseline. v-sftp's successful close is already a durable staged publication and it does not advertise the OpenSSH fsync extension. This aligns file-data durability more fairly, but it does not fully equate parent-directory namespace durability. The latest run completed, but exhibited material within-run variance; do not claim a reliable speedup or regression from it. See [BENCHMARKS.md section 27](../../BENCHMARKS.md#27-durability-aligned-sftp-throughput-comparison-2026-12-18).

## Remaining release-owner and target-environment gates

These are external approvals or deployment actions, not unimplemented repository tasks:

1. Written Couchbase Lite Community binary distribution clearance or appropriate commercial redistribution rights.
2. Independent third-party security review and documented risk acceptance, including manual applicability triage of the NVD High/Critical cross-references in [the dependency/security review](../DEPENDENCY_SECURITY_REVIEW.md).
3. Provision and escrow the age identity; approve protected off-host backup destination, retention, access policy, RPO and RTO.
4. Production CSI/storage-class restore rehearsal, network policy and secret integration.
5. Representative target-hardware capacity/soak testing and actual systemd lifecycle rehearsal.
6. Approved release/operations owners, semantic version/tag, immutable package/image publication, checksums, SBOM, provenance and go-live sign-off.
7. Optional: target-host writable-FUSE acceptance if that capability is to be enabled.

## Explicitly deferred

- Preceding-release rollback rehearsal/tooling: future feature only, not a current release requirement.
- Full OCI image config/layer byte-for-byte reproducibility; deterministic application executables, critical service-directory metadata, SBOM and provenance are the supported guarantees.
- Multi-process/multi-replica shared writable storage and concurrent daemon/FUSE ownership.
- Idle-volume eviction pending safe session-scoped leases.
- Formal production performance SLOs pending target-hardware evidence and owner approval.
- RPM, Nix/NixOS distribution, non-Linux and non-amd64 release targets.

## Documentation authority

- [README](../../README.md): user-facing project overview and navigation.
- [Roadmap](../../ROADMAP.md): scope, completed work and deferred items.
- [Production go-live checklist](../PRODUCTION_GO_LIVE.md): authoritative release approval checklist.
- [Engineering audit index](../WORKSTREAM_AUDIT.md): evidence navigation.
- [Benchmark register](../../BENCHMARKS.md): measurement methods and results.

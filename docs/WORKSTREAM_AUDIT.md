# Storage Adapter Workstream — Current Status

**Status date:** 18 December 2026  
**Branch:** `workstream/storage-adapter`  
**Latest branch documentation commit observed:** `0224d8d858`  
**Latest code/packaging hardening commit:** `3f578884adc303e1a75ca1f323df12c47385509d`  
**Production posture:** NOT APPROVED — external release-owner and target-environment gates remain open.

This document reconciles the current branch state, repository-owned implementation, measured performance, and work still required. It supersedes older progress notes where their chronology or wording is less precise; it does not replace the detailed architecture and implementation record in [the storage-adapter workstream](workstreams/storage-adapter.md) or the release authority in [the production go-live checklist](PRODUCTION_GO_LIVE.md).

## Executive finding

The CompactFS storage-adapter implementation for the supported Linux amd64, single-process SFTP deployment is complete at repository level. There are no currently identified unimplemented repository tasks required to deliver that supported SFTP scope. The branch contains the storage adapter, per-account CompactFS volumes, Couchbase Lite account/authentication persistence, atomic staged publication, crash recovery, process ownership, SFTP interoperability, package/container/Kubernetes deployment, backup/restore, observability, capacity limits and operator documentation.

The open checkboxes in the engineering audit and production checklist are predominantly **external release gates**, not unfinished code. Do not reopen completed implementation or introduce speculative features merely to make those checkboxes disappear.

## Implemented and repository-validated

- CompactFS is the production filesystem engine for SFTP and Linux FUSE. Couchbase Lite is retained for account/authentication documents only.
- Account-isolated volumes, sparse chunk indexing, bounded caches, stable reader snapshots, concurrent reads, staged writes and atomic publication are implemented.
- Recovery reclaims abandoned staging while preserving the last published namespace. Process locks prevent concurrent daemon/FUSE/backup ownership.
- SFTP permissions, path confinement, SSH password/public-key authentication, session admission, authentication throttling and redacted diagnostics are implemented.
- Linux FUSE shares the CompactFS volume layout but is separately gated; writable FUSE is not part of SFTP GA.
- Cold backup/restore covers account state, filesystem volumes and host identity; encrypted backup, checksum verification and interrupted-restore handling are tested.
- Non-root OCI deployment, Debian package lifecycle, systemd hardening, Kubernetes single-replica deployment, probes, private metrics, alert templates and operational runbooks are present.
- Startup validates the descriptor budget. The 32-volume resource-envelope measurement and ENOSPC/EDQUOT failure semantics are documented and tested.

## Validation evidence and chronology

Current progress and evidence are recorded in [the storage-adapter status](workstreams/storage-adapter-status.md) and [the production go-live checklist](PRODUCTION_GO_LIVE.md). The material passing runs include:

| Area | Evidence |
|---|---|
| Core, race, vet, compile and manager capacity/readiness | [Core #50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) |
| SFTP protocol, encrypted backup/restore and interrupted-restore signal handling | [Integration #50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929) |
| OpenSSH interoperability | [OpenSSH #50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) |
| Kernel-mounted FUSE lifecycle | [FUSE #50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) |
| Storage and 32-volume capacity benchmark | [Storage #50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531) |
| Kubernetes schema and live disposable-kind PVC restore | [Kubernetes #50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115), [live restore #50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088) |
| Debian package lifecycle | [Package #50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214) |
| Go dependency/security audit | [Security #50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244) |
| Container non-root persistence, SBOM/provenance, Grype gate and deterministic application payload | [Container #50354818715](https://github.com/zharia/v-sftp/actions/runs/50354818715) |

The latest Docker hardening code head `3f578884` independently passed Kubernetes schema validation (#50346460471), live disposable-kind backup/restore (#50346460467) and security audit (#50346460474). Its container acceptance run (#50346460709) was cancelled; this does not invalidate the later successful container acceptance #50354818715, which ran against the subsequent container-hardening implementation. Runtime acceptance evidence is intentionally reported by the exact tested SHAs in the controlling audit rather than represented as one fictitious all-workflows-on-one-commit run. The latest commits after these code baselines are documentation reconciliation.

## Performance disposition

CompactFS is selected and should not be reopened as a backend-selection exercise. The paired end-to-end SFTP comparison is in [BENCHMARKS.md](../BENCHMARKS.md), section 26.

The latest recorded CompactFS comparison shows:
- 16 MiB uploads: 7.2% faster than OpenSSH at one CPU and 18.9% faster at two CPUs.
- 1 MiB uploads: 15.2% faster at two CPUs; approximately level at one CPU.
- Small uploads remain slower (approximately 22–40% depending on size/CPU).
- Downloads remain slower at every measured size, with the gap narrowing for the largest one-CPU case.

These are measured loopback results on the recorded runner, not production SLOs. The next worthwhile engineering investigation is limited to small-file upload latency and download throughput. Any optimisation must preserve durability, atomic publication and packet-buffer ownership, and must be accepted by the same paired end-to-end workload. No optimisation should be claimed from an isolated storage microbenchmark alone. Formal SLOs and representative hardware/soak acceptance remain release-owner decisions.

## Remaining work

### Release-owner, legal and target-environment gates

1. **Backup policy and key custody:** provision/escrow the age identity; select protected off-host backup storage; approve retention, access controls, RPO and RTO.
2. **Dependency distribution rights:** obtain written Couchbase Lite C Community binary distribution clearance or appropriate commercial rights before external distribution of the bundled runtime.
3. **Independent security review:** complete third-party review and record release-owner/operations-owner risk acceptance, including manual applicability review of the NVD cross-references in the dependency/security report.
4. **Production Kubernetes validation:** repeat restore on the actual CSI/storage class and topology; validate capacity/expansion, network policy and secret integration.
5. **Target hardware operations:** run sustained capacity/soak testing on representative production hardware and storage; rehearse actual PID-1-managed systemd lifecycle where applicable.
6. **Release publication:** identify release and operational owners, approve a semantic version/tag, publish immutable package/image assets, checksums, SBOM and provenance, and record go-live approval.
7. **Writable FUSE (optional separate approval):** perform target-host mount/unmount-failure and operational handover acceptance only if writable FUSE is to be enabled. It is not an SFTP GA blocker.

### Explicitly deferred, not outstanding delivery work

- Preceding-release rollback rehearsal/tooling is a potential future feature only, as explicitly directed; it is not a current release requirement.
- Full OCI image config/layer byte-for-byte reproducibility is optional; deterministic application executables, critical service-directory metadata, SBOM and provenance are the supported guarantees.
- Multi-process/multi-replica shared writable volumes, concurrent daemon and standalone FUSE ownership, idle-volume eviction, non-Linux and non-amd64 builds, and formal performance SLOs are outside the supported release scope unless separately authorised.

## Continuation policy

Continue only where there is a concrete repository defect, a required acceptance gap within the supported SFTP scope, or an explicitly approved performance improvement. Keep work on `workstream/storage-adapter`; do not create another branch, PR or merge. Update this status and the detailed audit when evidence changes. Do not ask the user to test each intermediate change; complete a coherent implementation and validation batch before reporting.



## Final lifecycle review — 18 December 2026

The final adapter pass found and corrected a shutdown/mutation serialization omission in directory metadata updates. The adapter now rejects post-close directory metadata changes with `os.ErrClosed`, serializes directory attribute persistence against namespace mutations and shutdown, and invalidates derived listing snapshots around the metadata update. Regression coverage is included in `TestSetMetadataSupportsDirectoryModeAndTimestamps`. Code/test head: `95c77064c39abd03a2c4952ecb2bbff67a25dd84`.

CI was triggered against that exact SHA: core #50367216570; integration #50367216717; FUSE #50367216591; end-to-end #50367216935; storage benchmark #50367216968; container #50367216726; Kubernetes #50367216930; live Kubernetes backup/restore #50367216618; security/dependency #50367216679. At audit update time these were pending/in progress. Runs on the intermediate commits were cancelled by later pushes and must not be counted as successful validation. See [the current storage-adapter status](workstreams/storage-adapter-status.md) for the reconciled record.


## Final implementation and CI disposition — 18 December 2026

Final code SHA: `95c77064c39abd03a2c4952ecb2bbff67a25dd84`. Directory `SetMetadata` now serializes with namespace mutations and shutdown, invalidates directory-list snapshots around durable updates, and returns `os.ErrClosed` after close. Regression coverage is included.

All nine final-SHA workflows passed: core CI #50367216570; integration #50367216717; kernel FUSE #50367216591; end-to-end #50367216935; Kubernetes schema #50367216930; live Kubernetes PVC backup/restore #50367216618; storage benchmark/capacity #50367216968; security and dependency audit #50367216679; container acceptance #50367216726. The reachable Go vulnerability scan reported no vulnerabilities. Container acceptance passed clean rebuilds, deterministic payload checks, SBOM, Grype high-severity gate, provenance attestation, hardened non-root runtime and persistent restart.

The final paired benchmark and 32-volume resource results are recorded in [the consolidated status](workstreams/storage-adapter-status.md). Notably, 32 active volumes used about 8,265 descriptors and 354 goroutines including baseline; this is consistent with 256 raw-writeback shard directory handles per volume and is covered by the packaged systemd unit's `LimitNOFILE=65536` plus its 9,024-descriptor requirement. It is a documented capacity constraint, not an observed leak.

Repository implementation and automated validation for the supported Linux amd64 single-process SFTP scope are complete. Remaining items are external production approvals and target-environment rehearsals: Couchbase Lite distribution rights, independent security review/risk acceptance, off-host backup and key custody/retention/RPO/RTO, production CSI restore rehearsal, optional writable-FUSE target acceptance, and release-owner sign-off. Rollback rehearsal remains future work only.

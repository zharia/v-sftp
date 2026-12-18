# Storage Adapter Workstream — Current Status

**Status date:** 18 December 2026  
**Branch:** `workstream/storage-adapter`  
**Latest branch documentation commit observed:** `0224d8d858`  
**Latest code/packaging hardening commit:** `3f578884adc303e1a75ca1f323df12c47385509d`  
**Production posture:** NOT APPROVED — external release-owner and target-environment gates remain open.

This document reconciles the current branch state, repository-owned implementation, measured performance, and work still required. It supersedes older progress notes where their chronology or wording is less precise; it does not replace the detailed acceptance register in [WORKSTREAM_AUDIT.md](../WORKSTREAM_AUDIT.md) or the release authority in [PRODUCTION_GO_LIVE.md](../PRODUCTION_GO_LIVE.md).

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

The consolidated repository evidence is recorded in [WORKSTREAM_AUDIT.md](../WORKSTREAM_AUDIT.md) and [PRODUCTION_GO_LIVE.md](../PRODUCTION_GO_LIVE.md). The material passing runs include:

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

CompactFS is selected and should not be reopened as a backend-selection exercise. The paired end-to-end SFTP comparison is in [BENCHMARKS.md](../../BENCHMARKS.md), section 26.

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
7. **Writable FUSE (separate capability qualification):** repository-hosted kernel acceptance exercises real writes, fsync-versus-release visibility, atomic publication, old-descriptor snapshots, sparse extension, truncate, rename, unlink and remount persistence. The remaining qualification is deployment-specific: repeat the acceptance on the intended host kernel/FUSE helper under the actual service account and mount/security policy, then record operational handover. Until that target-host evidence exists, writable FUSE is repository-qualified but not production-approved. It is not an SFTP GA blocker.

### Explicitly deferred, not outstanding delivery work

- Preceding-release rollback rehearsal/tooling is a potential future feature only, as explicitly directed; it is not a current release requirement.
- Full OCI image config/layer byte-for-byte reproducibility is optional; deterministic application executables, critical service-directory metadata, SBOM and provenance are the supported guarantees.
- Multi-process/multi-replica shared writable volumes, concurrent daemon and standalone FUSE ownership, idle-volume eviction, non-Linux and non-amd64 builds, and formal performance SLOs are outside the supported release scope unless separately authorised.

## Continuation policy

Continue only where there is a concrete repository defect, a required acceptance gap within the supported SFTP scope, or an explicitly approved performance improvement. Keep work on `workstream/storage-adapter`; do not create another branch, PR or merge. Update this status and the detailed audit when evidence changes. Do not ask the user to test each intermediate change; complete a coherent implementation and validation batch before reporting.



## Additional adapter hardening — 18 December 2026

A final lifecycle review found that directory `SetMetadata` did not participate in the adapter's mutation/shutdown serialization. It could race filesystem shutdown and return a storage-layer error rather than the adapter's closed-state contract. The directory metadata path now rejects operations after shutdown, serializes its update and metadata durability barrier with namespace mutations, and invalidates derived directory-list snapshots around the update. Regression coverage extends `TestSetMetadataSupportsDirectoryModeAndTimestamps` to assert that a post-close directory metadata update returns `os.ErrClosed`.

Implementation and regression-test commits:
- `f9021351e924d03ce76c94a7f3c8b1fb259f72ae` — serialize directory metadata mutation with shutdown and cache invalidation.
- `ea89dd00caf6466771857da132ad4372e922db03` — add post-close regression assertion.
- `95c77064c39abd03a2c4952ecb2bbff67a25dd84` — add early closed-state rejection so the adapter contract is returned before path resolution.

The final code head is `95c77064c39abd03a2c4952ecb2bbff67a25dd84`. The following workflows were triggered for that exact SHA and were still running at the time of this status update: core CI #50367216570, integration #50367216717, FUSE #50367216591, end-to-end #50367216935, storage benchmarks #50367216968, container acceptance #50367216726, Kubernetes schema/deployment #50367216930, live Kubernetes backup/restore #50367216618, and security/dependency audit #50367216679. Their completion status must be checked before treating this code head as fully validated. Earlier runs for intermediate commits were cancelled by subsequent pushes and are not evidence for this final SHA.


## Final implementation and validation — 18 December 2026

### Lifecycle correction

Directory `SetMetadata` now checks the closed-state contract, serializes directory attribute persistence against namespace mutations and shutdown, and invalidates derived directory-list snapshots around the durable update. `TestSetMetadataSupportsDirectoryModeAndTimestamps` now asserts post-close updates return `os.ErrClosed`. The final implementation SHA is `95c77064c39abd03a2c4952ecb2bbff67a25dd84`.

### Final-SHA CI — all workflows passed

Every workflow below completed successfully against the same implementation SHA `95c77064c39abd03a2c4952ecb2bbff67a25dd84`; there are no cancelled or pending runs in this final validation set.

| Validation | Run | Result |
|---|---:|---|
| Core CI: unit tests, race checks, vet, compile and benchmark harness | [50367216570](https://github.com/zharia/v-sftp/actions/runs/50367216570) | PASS |
| Integration: storage contract, SFTP protocol/disconnect, encrypted backup, interrupted restore | [50367216717](https://github.com/zharia/v-sftp/actions/runs/50367216717) | PASS |
| Kernel-mounted FUSE lifecycle | [50367216591](https://github.com/zharia/v-sftp/actions/runs/50367216591) | PASS |
| End-to-end acceptance | [50367216935](https://github.com/zharia/v-sftp/actions/runs/50367216935) | PASS |
| Kubernetes schema/deployment validation | [50367216930](https://github.com/zharia/v-sftp/actions/runs/50367216930) | PASS |
| Live Kubernetes deployment, PVC and cold backup/restore | [50367216618](https://github.com/zharia/v-sftp/actions/runs/50367216618) | PASS |
| Storage benchmarks and capacity envelope | [50367216968](https://github.com/zharia/v-sftp/actions/runs/50367216968) | PASS |
| Go vulnerability scan and dependency licence/SBOM inventory | [50367216679](https://github.com/zharia/v-sftp/actions/runs/50367216679) | PASS |
| Container reproducibility, SBOM, Grype high-severity gate, provenance, hardened non-root runtime and persistent restart | [50367216726](https://github.com/zharia/v-sftp/actions/runs/50367216726) | PASS |

The reachable Go vulnerability scan reported **no vulnerabilities found**. Container acceptance completed both clean builds, deterministic application-payload comparison, image SBOM generation, vulnerability scan, provenance attestation, non-root/read-only runtime acceptance, persistent-state verification and restart.

### Performance and capacity findings

Paired backend measurements ran on the same AMD EPYC 7763 runner, Linux amd64, one CPU, five repetitions. These are microbenchmarks of warmed/local adapter paths, not production SFTP throughput or disk guarantees.

- 4 KiB writes: CompactFS approximately 5.67–5.70 MB/s; Couchbase approximately 5.0–5.4 MB/s.
- 1 MiB writes: CompactFS approximately 1.17–1.29 GB/s; Couchbase approximately 358–365 MB/s.
- Warm 4 KiB reads: CompactFS approximately 489–509 MB/s; Couchbase approximately 865–995 MB/s.
- Warm 1 MiB reads: CompactFS approximately 20.9–22.6 GB/s; Couchbase approximately 23.3–25.0 GB/s.
- Cached path stat: CompactFS approximately 0.95 μs at depth 1, 1.43 μs at depth 3 and 2.33 μs at depth 6; Couchbase approximately 17–22 μs across those depths.
- Cached 256-entry directory listing: CompactFS approximately 21.2 μs; Couchbase approximately 42–45 μs.
- CompactFS backend-synced writes: approximately 3.6 MB/s for 4 KiB and 0.79–0.86 GB/s for 1 MiB.

The 32-volume capacity test measured approximately 15.8 MB additional RSS, 8,256 additional file descriptors, and 352 additional goroutines. This matches the CompactFS raw-writeback design's 256 open shard-directory handles per volume; the packaged systemd unit already sets `LimitNOFILE=65536` and documents the 9,024-descriptor startup requirement for 32 volumes. Metadata, immutable-object and raw-writeback footprints were approximately 1.0 MiB, 1.875 MiB and 1.878 MiB respectively in this test. The default 32-volume limit and host descriptor requirement remain explicit capacity constraints, not a newly discovered leak.

Namespace reopen measured about 5 ms at 1,000 entries, 39 ms at 10,000, and 508 ms at 100,000 entries. This is recorded as a scaling baseline, not a release blocker.

### Release disposition

Repository implementation and automated validation for the supported Linux amd64, single-process SFTP scope are complete. The remaining release gates are external approvals and target-environment operations: Couchbase Lite distribution rights, third-party security review and risk acceptance, off-host backup/key custody and retention/RPO/RTO approval, production CSI/storage-class restore rehearsal, target-host writable-FUSE acceptance if that optional capability is required, and release-owner sign-off. These are not represented as completed by CI.

Preceding-release rollback rehearsal remains explicitly deferred as a future feature, not a current blocker. Multi-process/shared-writable-volume operation and other out-of-scope deployment modes remain excluded.


## Writable FUSE qualification clarification — 18 December 2026

The kernel-mounted acceptance suite is a functional write-path test, not just a lifecycle smoke test. It mounts the production CompactFS adapter through Linux VFS and exercises create/write, random-offset replacement, fsync, truncate, rename, unlink and remount persistence. The test has been strengthened to assert the key publication boundary: after `fsync` but before handle release, a fresh storage-level read must still see the previous committed version; successful release then publishes the replacement. It also verifies that an already-open descriptor retains its old inode snapshot. The updated acceptance must pass on the resulting commit before repository qualification is marked complete. Target-host kernel/helper/service-account acceptance remains a distinct deployment gate.


## Writable FUSE acceptance result — 18 December 2026

The strengthened kernel-mounted writable-FUSE acceptance passed on code commit `e4470e2cb683ba6d3ca8260cbb2a28a8f467027d`:

- [Kernel-mounted FUSE acceptance #50370194254](https://github.com/zharia/v-sftp/actions/runs/50370194254) — PASS. The Linux kernel FUSE lifecycle job completed successfully, including the actual mounted filesystem operations and the new fsync-before-release publication-boundary assertion.
- [Package validation #50370194260](https://github.com/zharia/v-sftp/actions/runs/50370194260) — PASS.
- [Kubernetes deployment validation #50370194297](https://github.com/zharia/v-sftp/actions/runs/50370194297) — PASS.
- [Security/dependency audit #50370194304](https://github.com/zharia/v-sftp/actions/runs/50370194304) — PASS.
- [Integration acceptance #50370194307](https://github.com/zharia/v-sftp/actions/runs/50370194307) — PASS, including storage contract/recovery, SFTP protocol/disconnect, encrypted backup and interrupted-restore preservation.

At the time of this update, the remaining checks for the same code SHA were still running: [Core CI #50370194380](https://github.com/zharia/v-sftp/actions/runs/50370194380) (CompactFS race check), and [container acceptance #50370194271](https://github.com/zharia/v-sftp/actions/runs/50370194271) (clean rebuild/reproducibility and hardened runtime). [Live Kubernetes deployment and PVC backup/restore #50370194268](https://github.com/zharia/v-sftp/actions/runs/50370194268) subsequently completed successfully. These in-progress checks must be polled to completion before declaring the full validation batch green; no failure has been identified in the available results.

**Qualification disposition:** repository-level writable FUSE functional qualification is now PASS. The remaining boundary is deployment-specific acceptance on the intended production host: kernel version/configuration, FUSE helper version, service identity, mount options, and host security policy. The GitHub-hosted kernel acceptance does not certify those external conditions. Writable FUSE remains separate from SFTP GA.


## Final technical follow-through — 18 December 2026

### Staged creation path

The staged writer now creates the temporary namespace entry with its final initial mode and opens the returned inode directly through CompactFS's `OpenCreatedData` capability (falling back to `OpenData` for other access implementations). This avoids the extra lookup and zero-size quota/metadata update performed by `CreateData`. The private staging-directory inode is cached behind its own mutex because the directory is immutable after creation. Regression coverage explicitly verifies the mode of a newly published file and existing preserve/append behavior.

Implementation: `667cf2313a2760fe406b8b0b564bbbfe7e6d0411`; regression test: `163141f9ae9cfd6b0cd7a981217a067a3acbc64d`.

### Sequential-read experiment

A bounded per-reader read-ahead cache was prototyped and tested against the paired SFTP workload. It did not establish a repeatable throughput improvement and introduced additional per-handle state/locking. It has therefore been removed; the production reader retains the simpler direct `ReadAt` path. No unproven read-cache complexity is being retained.

### Benchmark methodology correction

The earlier paired SFTP benchmark did not align durability boundaries: V-SFTP's successful `CLOSE` is a durable staged publication, whereas OpenSSH's ordinary `CLOSE` does not request `fsync`. The benchmark now invokes OpenSSH's `fsync@openssh.com` extension for the external OpenSSH baseline before close. V-SFTP continues to use its own durable `CLOSE` boundary; it does not advertise the OpenSSH fsync extension. This makes the comparison materially fairer for file-data durability while retaining the documented distinction that V-SFTP also durably commits its namespace publication.

Benchmark harness change: `5ee4e6580a1a6eaf9665cef9b8f0856f55a391aa`. The corresponding paired run is [SFTP throughput #50385654210](https://github.com/zharia/v-sftp/actions/runs/50385654210); it completed successfully. The sample was materially noisy and is not treated as a performance acceptance result; see [BENCHMARKS.md](../../BENCHMARKS.md), section 27, for the durability boundary and interpretation.

### Writable FUSE

Repository-level writable FUSE functional qualification remains PASS on [kernel-mounted acceptance #50370194254](https://github.com/zharia/v-sftp/actions/runs/50370194254). Deployment-host qualification remains external and must not be conflated with the repository runner.

### Latest validation batch

The code under test includes the staged-creation change and the reverted read-cache experiment. The final validation batch now reports:

| Validation | Run | Result |
|---|---:|---|
| Core unit tests, race checks, vet, package compilation and benchmark harness compilation | [#50385638123](https://github.com/zharia/v-sftp/actions/runs/50385638123) | PASS |
| SFTP protocol, disconnect, backup and interrupted-restore integration | [#50385638327](https://github.com/zharia/v-sftp/actions/runs/50385638327) | PASS |
| Debian package and manual-page validation | [#50385638131](https://github.com/zharia/v-sftp/actions/runs/50385638131) | PASS |
| Go vulnerability and dependency licence audit | [#50385638087](https://github.com/zharia/v-sftp/actions/runs/50385638087) | PASS |
| Kubernetes schema/deployment validation | [#50385638090](https://github.com/zharia/v-sftp/actions/runs/50385638090) | PASS |
| Live Kubernetes deployment and PVC cold backup/restore | [#50385638028](https://github.com/zharia/v-sftp/actions/runs/50385638028) | PASS |
| Kernel-mounted writable FUSE | [#50385077754](https://github.com/zharia/v-sftp/actions/runs/50385077754) | PASS |
| Durability-aligned SFTP/OpenSSH throughput benchmark | [#50385654210](https://github.com/zharia/v-sftp/actions/runs/50385654210) | PASS; noisy sample, not a performance gate |
| Container reproducibility, SBOM, dependency scan, provenance and hardened persistent restart | [#50385638043](https://github.com/zharia/v-sftp/actions/runs/50385638043) | IN PROGRESS — native/OS dependency scan step; no failure reported |

All completed checks are green. The container acceptance workflow is the sole remaining CI item in this batch; do not claim the complete batch is green until it finishes.

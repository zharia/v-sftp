## Directory metadata lifecycle hardening — 18 December 2026

Directory metadata updates now share the adapter's mutation/shutdown serialization, invalidate derived directory-list snapshots around durable metadata changes, and consistently reject updates after close with `os.ErrClosed`. Regression coverage verifies the post-close contract. Implementation/test head: `95c77064c39abd03a2c4952ecb2bbff67a25dd84`. Final-SHA CI is tracked in [the consolidated status](docs/workstreams/storage-adapter-status.md); do not infer success from cancelled intermediate runs.

# v-sftp Roadmap

**Current storage decision:** CompactFS is the standard filesystem engine for SFTP and Linux FUSE. Couchbase Lite is retained solely for account/authentication records. Production provisioning starts with clean stores; all existing data is seeded development data and migration is not a release requirement.

**Current posture: NOT APPROVED FOR PRODUCTION.** Repository-owned implementation for the supported Linux amd64 SFTP scope is complete; remaining open items are release-owner, legal and target-environment gates. See the [current workstream status](docs/workstreams/storage-adapter-status.md), [engineering audit and acceptance register](docs/WORKSTREAM_AUDIT.md), and authoritative [production go-live checklist](docs/PRODUCTION_GO_LIVE.md).

## Completed in the CompactFS adoption

- [x] Pin CompactFS as a Go dependency and implement the account-isolated storage adapter.
- [x] Preserve V-SFTP's staged-write publication contract using private temporary inodes and namespace rename.
- [x] Restore CompactFS's bounded decoded-chunk cache and read-ahead defaults.
- [x] Allow concurrent ReadAt calls on shared readers while preserving exclusive close semantics.
- [x] Add a daemon-lifetime manager that shares one CompactFS engine per account across concurrent SFTP sessions.
- [x] Route production SFTP filesystem operations through CompactFS.
- [x] Port Linux FUSE to the same CompactFS volumes and invalidate kernel dentries after atomic file publication.
- [x] Retain optional legacy import utilities as non-production tooling; they are not part of fresh-install provisioning or release acceptance.
- [x] Configure persistent CompactFS storage for containers and Kubernetes.
- [x] Update backup/restore, release packaging, manuals and operator documentation for the two-store architecture.
- [x] Record paired end-to-end CompactFS/OpenSSH results and the remaining throughput gaps in [BENCHMARKS.md](BENCHMARKS.md).

## Remaining release work

Repository-owned SFTP implementation and acceptance are complete: Core CI #50339307841, SFTP integration/encrypted backup #50347158929, OpenSSH #50339307933, FUSE repository acceptance #50339307865, 32-volume capacity benchmark #50341766531, Kubernetes schema #50348706115, live kind PVC restore #50348706088, security audit #50348706244 and package/systemd validation #50347150214 passed. Container acceptance verifies non-root persistent-state restart and SBOM/provenance/Grype scanning. Two clean no-cache amd64 builds produced identical SHA-256 hashes for all three application executables in Container #50348706093. Full OCI image config/layer digests still differ due OS/package-manager layers, so no full OCI reproducibility claim is made.

The repository now records the 32-volume RSS/FD/goroutine/disk envelope and validates the daemon's required `RLIMIT_NOFILE` at startup; the packaged systemd unit provisions `LimitNOFILE=65536`. Disk-full ENOSPC/EDQUOT semantics are regression-tested, including preservation of the prior published file and explicit ambiguous-commit handling for a failed metadata barrier. Prometheus alert templates are provided at `deploy/monitoring/v-sftp-alerts.yaml`. The CI kernel/filesystem/architecture/native dependency baseline is recorded in `BENCHMARKS.md`.

The remaining gates require release-owner or target-environment action: provision/escrow the age identity and approve off-host retention/access controls/RPO/RTO; obtain written Couchbase Lite Community binary distribution clearance; complete independent third-party security review; validate production CSI/storage-class restore, network policy/secrets and target hardware capacity/soak; and select an approved release version/tag for immutable OCI/package publication. Full OCI image-layer reproducibility remains a known limitation; no reproducible-image claim is made. Writable FUSE remains a separate approval and is not part of SFTP GA. See the [engineering audit](docs/WORKSTREAM_AUDIT.md), [production go-live checklist](docs/PRODUCTION_GO_LIVE.md) and [dependency/security review](docs/DEPENDENCY_SECURITY_REVIEW.md) for exact evidence and owners.

The durability contract is deliberately bounded by fsync semantics; the product makes no unconditional hardware power-loss guarantee. Preceding-release rollback rehearsal is excluded from current release scope and tracked only as a potential future feature. These scope decisions do not waive backup integrity or restore safety.

## Data safety

Production starts from a fresh Couchbase Lite account store and empty CompactFS account-volume root. No production data migration is required. The persistent data directory contains the Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key; backup and restore treat these as one cold snapshot. Optional import tooling is not a prerequisite for deployment.

## Performance

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) showed 16 MiB uploads 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB uploads were 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH. These results support CompactFS as the standard filesystem engine without claiming superiority in every workload. The exact table and methodology are in [BENCHMARKS.md](BENCHMARKS.md).

## Explicitly deferred

- Concurrent SFTP-daemon and standalone-FUSE access, and multi-process or multi-replica access to one CompactFS account volume; current process locks intentionally enforce one owner at a time.
- Writable FUSE production enablement until target-host acceptance and separate approval.
- Removal of Couchbase Lite before account persistence has been moved to a replacement store.
- Production performance SLOs before target-hardware capacity and soak testing.
- Preceding-release rollback rehearsal/tooling: potential future feature only; deliberately not required for the current release.

A passing unit-test workflow is not production acceptance.


## Progress and scope update — 18 December 2026

Repository-owned implementation and validation are complete for the supported Linux amd64 SFTP product scope. The final evidence set is:

- Core CI, race tests, vet, compile, CompactFS manager readiness/capacity: [#50339307841](https://github.com/zharia/v-sftp/actions/runs/50339307841) — passed.
- SFTP protocol, encrypted backup/restore, disk-capacity failure semantics and interrupted-restore SIGTERM preservation: [#50347158929](https://github.com/zharia/v-sftp/actions/runs/50347158929) — passed.
- OpenSSH interoperability: [#50339307933](https://github.com/zharia/v-sftp/actions/runs/50339307933) — passed.
- Kernel-mounted FUSE lifecycle: [#50339307865](https://github.com/zharia/v-sftp/actions/runs/50339307865) — passed on the repository runner; writable FUSE remains separately gated.
- Storage benchmarks and 32-volume resource envelope: [#50341766531](https://github.com/zharia/v-sftp/actions/runs/50341766531) — passed.
- Kubernetes schema validation: [#50348706115](https://github.com/zharia/v-sftp/actions/runs/50348706115) — passed.
- Live disposable-kind PVC backup/restore: [#50348706088](https://github.com/zharia/v-sftp/actions/runs/50348706088) — passed.
- Go vulnerability and dependency licence audit: [#50348706244](https://github.com/zharia/v-sftp/actions/runs/50348706244) — passed.
- Container non-root persistence/log restart, SBOM, Grype scan and deterministic application executable hashes: [#50348706093](https://github.com/zharia/v-sftp/actions/runs/50348706093) — passed.
- Debian package generation, clean Bookworm install and package lifecycle: [#50347150214](https://github.com/zharia/v-sftp/actions/runs/50347150214) — passed.

The three application executables reproduce byte-for-byte across clean builds. Full OCI layer/config digest reproducibility is not claimed; OS/package-manager layers still differ. Release publication and immutable tags await an approved version.

Latest continuation: the resource-envelope work now enforces the calculated `RLIMIT_NOFILE` budget at daemon startup and provisions `LimitNOFILE=65536` in the Debian systemd unit. The descriptor-budget implementation's initial full acceptance batch on `b875359` passed; subsequent final Core, SFTP integration, package, Kubernetes, security and container acceptance is recorded in `docs/WORKSTREAM_AUDIT.md`. A subsequent whole-rootfs reproducibility assertion was over-broad and failed because OS package layers are mutable; the application executable hashes still matched. The check has been narrowed on `c934c57` to deterministic application binaries and critical service-directory metadata. Container acceptance #50353479691 passed the corrected deterministic-payload check. The follow-up Container acceptance #50354818715 passed the fail-closed Ubuntu High-severity Grype gate, SBOM generation, provenance attestation, non-root startup and persistent-state restart. The Grype report's NVD High/Critical cross-references are documented for independent applicability review. Full OCI layer/config digest reproducibility remains an explicitly optional future feature; deterministic application payload, service-directory metadata, SBOM and provenance are the supported guarantees.

An unreleased release-note draft is now prepared in `docs/RELEASE_NOTES.md` and linked from the README. Actual publication remains contingent on release-owner approval of a semantic version/tag and external distribution rights.

The remaining release gates are external rather than unimplemented repository tasks: operator provisioning/escrow of the age identity and approval of off-host retention/access controls/RPO/RTO; written Couchbase Lite Community binary distribution clearance; independent third-party security review; target CSI/storage-class restore, network policy and secrets integration; target-host systemd/FUSE handover where applicable; and representative production hardware capacity/soak. See the [engineering audit](docs/WORKSTREAM_AUDIT.md), [production go-live checklist](docs/PRODUCTION_GO_LIVE.md) and [dependency/security review](docs/DEPENDENCY_SECURITY_REVIEW.md).

Preceding-release rollback rehearsal/tooling is a potential future feature only. Backup integrity, cold restore and interrupted-restore safety remain mandatory. The durability contract remains bounded by fsync semantics. Clean fresh provisioning is supported; all existing data is seeded development data and no production data migration is required.


## Final validation

The final storage-adapter implementation SHA `95c77064c39abd03a2c4952ecb2bbff67a25dd84` passed all nine CI and acceptance workflows. The consolidated record includes the lifecycle fix, test run links, benchmark findings, capacity envelope and external release gates: [storage adapter status](docs/workstreams/storage-adapter-status.md).

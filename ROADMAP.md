# v-sftp Roadmap

**Current storage decision:** CompactFS is the standard filesystem engine for SFTP and Linux FUSE. Couchbase Lite is retained solely for account/authentication records. Production provisioning starts with clean stores; all existing data is seeded development data and migration is not a release requirement.

**Current posture: NOT APPROVED FOR PRODUCTION.** The [engineering audit and trackable acceptance register](docs/WORKSTREAM_AUDIT.md) records implementation findings and outstanding work; the production go-live checklist in [docs/PRODUCTION_GO_LIVE.md](docs/PRODUCTION_GO_LIVE.md) remains authoritative for release approval.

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

Repository-owned SFTP implementation and acceptance are complete: Core CI #50339307841, SFTP integration/encrypted backup #50339308121, OpenSSH #50339307933, FUSE repository acceptance #50339307865, 32-volume capacity benchmark #50341766531, Kubernetes schema #50346460471, live kind PVC restore #50346460467, security audit #50346460474 and package/systemd validation #50340523262 passed. Container acceptance verifies non-root persistent-state restart and SBOM/provenance/Grype scanning. Two clean no-cache amd64 builds produced identical SHA-256 hashes for all three application executables in Container #50346524402. Full OCI image config/layer digests still differ due OS/package-manager layers, so no full OCI reproducibility claim is made.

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

Current repository acceptance: Core #50331211527; SFTP integration including daemon SIGTERM and encrypted backup/restore #50333031399; OpenSSH #50331211496; container build/SBOM/Grype/provenance/non-root persistence #50332669237; Kubernetes schema #50332753568; Debian package #50333031496; Go security/licence audit #50331831538; and kernel-mounted FUSE #50331211458. All passed. Live kind PVC backup/restore #50332766094 passed. Repository FUSE acceptance does not grant target-host FUSE approval.

Preceding-release rollback rehearsal/tooling is a potential future feature only. Backup integrity, cold restore and interrupted-restore safety remain mandatory.

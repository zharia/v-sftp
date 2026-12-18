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

Core CI, SFTP integration, OpenSSH interoperability, container persistence, Kubernetes manifest/image validation and live kind PVC backup/restore have passed on implementation commit `5e05406c696fbd17ef86cc813bcfd836abb0baf7`. Debian package lifecycle acceptance is being rerun after correcting the executable mode of the maintainer scripts and adding an assertion that the generated package contains and executes its post-install account-creation hook. See [the engineering audit](docs/WORKSTREAM_AUDIT.md) for current run IDs.

Repository-hosted CI is not production approval. The remaining gates are external or require operator decisions: target-host writable FUSE acceptance; target CSI/storage-class restore; representative hardware capacity and soak; independent dependency/security review; defined alerting, retention, encryption, RPO/RTO and access-control policy; and target-platform installation/rollback rehearsal. Do not represent these as completed by GitHub-hosted tests.

## Data safety

Production starts from a fresh Couchbase Lite account store and empty CompactFS account-volume root. No production data migration is required. The persistent data directory contains the Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key; backup and restore treat these as one cold snapshot. Optional import tooling is not a prerequisite for deployment.

## Performance

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) showed 16 MiB uploads 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB uploads were 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH. These results support CompactFS as the standard filesystem engine without claiming superiority in every workload. The exact table and methodology are in [BENCHMARKS.md](BENCHMARKS.md).

## Explicitly deferred

- Concurrent SFTP-daemon and standalone-FUSE access, and multi-process or multi-replica access to one CompactFS account volume; current process locks intentionally enforce one owner at a time.
- Writable FUSE production enablement until target-host acceptance and separate approval.
- Removal of Couchbase Lite before account persistence has been moved to a replacement store.
- Production performance SLOs before target-hardware capacity and soak testing.

A passing unit-test workflow is not production acceptance.

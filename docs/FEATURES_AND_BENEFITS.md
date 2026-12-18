# Features and benefits

## Overview

v-sftp is an open-source, self-hosted SFTP service written in Go. It keeps SSH/SFTP as the protocol boundary and separates identity from file persistence:

- **Couchbase Lite C** stores account and authentication records.
- **CompactFS** stores per-account filesystem metadata and file content.
- **SFTP and Linux FUSE** use the same CompactFS account volumes.

There is no SQL runtime filesystem or account backend, and no host-directory fallback for user payloads. SQLite and PostgreSQL are supported only as one-time account migration sources.

## Filesystem architecture

CompactFS is the standard filesystem engine for SFTP and Linux FUSE. Each account receives an isolated volume under `FILESYSTEM_STORAGE_DIR`. The volume contains bbolt namespace metadata, immutable chunk objects and recoverable raw-writeback state.

The v-sftp adapter preserves a staged-write contract: content is written to private temporary inodes and atomically published into the namespace when the writer closes successfully. Existing readers retain their original inode across replacement. Sparse files avoid allocating storage for unwritten regions, and directory listings use a bounded cache.

A daemon-owned volume manager shares one CompactFS engine per account across concurrent SFTP sessions. Multiple independent server processes or replicas opening the same account volume are not supported.

## SFTP and FUSE

The service supports password and SSH public-key authentication, isolated per-account virtual roots, account-level read/list/write/delete permissions, and standard SFTP file and namespace operations.

The Linux FUSE adapter mounts the same CompactFS account volume used by SFTP. Changes made through one interface are visible through the other. FUSE writes are staged and atomically published on successful release; the adapter invalidates the kernel's cached directory entry after publication so subsequent path lookups resolve the new inode.

The historical `mount-couchbase-fuse` command remains as a compatibility alias for `mount-fuse`; it no longer mounts Couchbase filesystem data. See [the FUSE guide](COUCHBASE_FUSE.md) for requirements and supported operations.

## Accounts and identity

Account documents, username indexes and account-ID allocation are maintained transactionally in Couchbase Lite. Password hashes use bcrypt; public keys use OpenSSH authorized-key form. The account store remains separate from file payload persistence.

## Migration and data safety

Existing installations may contain file data in the former Couchbase Lite filesystem. The one-time `v-sftp-migrate-filesystem` utility copies each account's directory tree into CompactFS, verifies file content with SHA-256 read-back, preserves file modes and file modification/access timestamps, and refuses conflicting destination content or metadata. Restart skips only identical content and metadata. Directory structure and modes are preserved.

The daemon and direct FUSE mounts refuse to start while legacy filesystem data remains unmigrated. Stop the service and mounts, take a cold backup, migrate, and verify representative SFTP reads and writes before removing the source data. Backups must include the Couchbase Lite account database, all CompactFS account volumes and the SSH host key as one consistent snapshot.

## Operations and deployment

- Readiness checks startup completion and Couchbase Lite account-store connectivity; it does not claim to perform a per-request CompactFS integrity check.
- Storage diagnostics report account-store and CompactFS filesystem health separately.
- Backup and restore preserve both storage roots and the SSH host identity.
- The supported initial deployment profile is one Linux process and one persistent data volume. Multi-replica access is deferred.
- Linux amd64 Debian and OCI packaging are provided; the native Couchbase Lite runtime is required for the account store.

## Performance

The project maintains separate storage microbenchmarks and paired end-to-end SFTP comparisons against OpenSSH. Results are workload-dependent: recent paired runs show large uploads competitive with or faster than OpenSSH in some configurations, while small transfers and downloads remain slower. See [BENCHMARKS.md](../BENCHMARKS.md) for the methodology and full measurements. No claim of universal superiority is made.

## Explicitly deferred

- Multi-process or multi-replica access to a shared CompactFS account volume.
- Production enablement of writable FUSE before target-host acceptance and separate approval.
- Removal of Couchbase Lite before account persistence is migrated to a replacement store.
- Production throughput SLOs before target-hardware capacity and soak testing.

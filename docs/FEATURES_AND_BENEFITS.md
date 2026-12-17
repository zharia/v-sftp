# Features and benefits

## Overview

v-sftp is an open-source, self-hosted SFTP service written in Go. SSH/SFTP remains the protocol boundary; Couchbase Lite C is the sole runtime persistence engine for account records, filesystem metadata and file payload blobs.

The design deliberately keeps filesystem state, authentication identities and account metadata within one embedded transactional database. There is no SQL runtime backend, separate SQL account service or host-directory payload fallback. A one-time migration utility can import legacy SQLite or PostgreSQL account records into Couchbase Lite.

## Why this architecture

- One database ownership and backup boundary for accounts, metadata and payloads.
- Transactional account creation, username uniqueness, account-ID allocation and filesystem namespace updates.
- Database-resident blobs avoid scattering file payloads across ordinary host paths.
- Chunk-indexed sparse files avoid dense allocation for unwritten regions.
- Stable file identity and staged writer publication support rename, replacement and concurrent readers.
- A project-owned CGo bridge uses the supported Couchbase Lite C API rather than an abandoned Go binding.
- Existing bcrypt hashes and OpenSSH public keys can be imported without changing account identity.

## Storage architecture

- Couchbase Lite C is the sole runtime persistence engine.
- Account documents use stable numeric IDs; SHA-256 username index documents and a monotonic ID sequence are updated transactionally.
- Filesystem nodes are documents with account ID, parent ID, name, type, mode, size and timestamps.
- File payloads are stored as chunk-indexed Couchbase Lite blob references.
- Unchanged chunk references are reused when content changes; changed chunks become new blobs.
- Full-sync durability is retained for published writes.
- The daemon owns the database process lock and transaction coordinator. Multiple processes opening the same database directory remain unsupported.

## SFTP and FUSE

The SFTP server and Linux FUSE adapter use the same storage contract and Couchbase Lite database. Implemented operations include metadata lookup, directory listing, chunk-backed reads, staged writes, read-your-writes, append, truncate, metadata updates, directory operations and transactional rename.

FUSE is an adapter over the same account-scoped virtual filesystem; it does not introduce a second persistence implementation.

## Operations and deployment

- Readiness checks the unified Couchbase Lite database.
- Cold backup/restore preserves account documents, filesystem metadata, blobs and SSH host identity together.
- The supported Kubernetes profile is a single replica with a persistent volume; multi-replica access is not enabled.
- Linux amd64 Debian and OCI packaging include the native Couchbase Lite runtime.
- The release includes a separate v-sftp-migrate-accounts utility for one-time import from legacy SQLite or PostgreSQL account databases.

## Performance work

The performance programme measures the actual Couchbase Lite adapter and compares SFTP transfers with OpenSSH. It covers small and large transfers, random-offset writes, append, metadata operations, directory listing and concurrent clients. Historical SQLite filesystem benchmarks are not representative of the current architecture.

Shared-blob upload batching reduces repeated blob creation for concurrent small writers. Its correctness is covered by regression tests; fresh paired benchmarks and storage profiles are required before claiming a throughput improvement.

## Configuration and migration

Build with Go 1.25 or later, CGo enabled, a C compiler and the pinned Couchbase Lite C runtime. Configure through process environment variables or an optional .env file. The principal storage settings are STORAGE_DB_DIR and STORAGE_DB_NAME.

For an existing installation, stop the daemon and run v-sftp-migrate-accounts against the old SQLite or PostgreSQL account database. The importer preserves account IDs, bcrypt hashes, public keys, permissions, disabled flags and timestamps. Verify account lookup and authentication before discarding the old source backup.

## Explicit non-goals

- SQL as a runtime account or filesystem backend.
- A second filesystem persistence adapter or host-directory payload store.
- Concurrent multi-process or multi-replica access to one Couchbase Lite database directory.
- Claiming production throughput or capacity from GitHub-hosted CI timings alone.

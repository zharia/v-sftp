# Features and benefits

## Overview

v-sftp is an open-source, self-hosted SSH/SFTP service written in Go. It provides familiar file-transfer interoperability while keeping account identity, per-user isolation, filesystem persistence and operational controls within an inspectable deployment.

The runtime architecture is intentionally specific:

- **Couchbase Lite C 4.1.3** stores account and authentication records only.
- **CompactFS** stores per-account filesystem metadata and file content.
- **SFTP and Linux FUSE** use the same CompactFS account volumes, with exclusive process ownership.

SQLite and PostgreSQL are not runtime backends. Optional legacy import utilities are not part of fresh production provisioning.

## Filesystem architecture

Each account receives an isolated CompactFS volume under `FILESYSTEM_STORAGE_DIR`. The volume contains bbolt namespace metadata, immutable local chunk objects and recoverable raw-writeback state. A daemon-lifetime manager shares one engine per account across that account's concurrent SFTP sessions.

Writes are staged privately and atomically published when the writer closes successfully. Sync persists recoverable staged state but does not publish the replacement. Existing readers retain their original view across replacement. Sparse files avoid allocating storage for unwritten regions. A staged-create fast path avoids redundant namespace work; a sequential read-ahead cache was evaluated and removed because it did not demonstrate repeatable gains.

Multiple independent server processes or replicas opening the same account volume are not supported. The daemon, standalone FUSE mount and backup/restore process are mutually exclusive owners.

## SFTP and identity

- SSH/SFTP with OpenSSH interoperability acceptance.
- Password authentication using bcrypt hashes and SSH public-key authentication.
- Isolated account roots and explicit read, list, write and delete permissions.
- Bounded connection/session admission and authentication throttling.
- Stable session permission snapshots: changes affect new sessions; established sessions retain their authentication-time snapshot until disconnected.

## Administration and operations

Account mutations are owned by the daemon. CLI, optional TUI and stdio MCP clients communicate through a permission-restricted local Unix socket; clients do not open the account database directly. The service provides liveness/readiness endpoints, structured logs, private Prometheus metrics, alert templates and storage diagnostics.

## Backup and deployment

The supported deployment profile is Linux amd64, one process, one writable service instance and one persistent data volume containing the Couchbase Lite account store, CompactFS volumes and SSH host key. Kubernetes uses a single replica and `Recreate` strategy.

Backups are cold snapshots and must include all three durable components. Recipient-based age encryption, checksum verification, staged restore and interrupted-restore preservation are implemented. Off-host backup destination, identity escrow, retention, access controls, RPO/RTO and production CSI restore remain operator gates.

## Linux FUSE

The FUSE adapter exposes the same CompactFS volume used by SFTP. Kernel-mounted repository acceptance covers write lifecycle, fsync-before-release visibility, atomic release publication, inode snapshots, sparse extension, truncate, rename, unlink and remount persistence. This is repository-level functional qualification, not blanket approval for every production host. Target-host kernel/helper/service identity/mount-policy acceptance remains required if FUSE is enabled.

See [the CompactFS FUSE guide](COUCHBASE_FUSE.md).

## Performance

The project maintains storage microbenchmarks and paired end-to-end SFTP comparisons against OpenSSH. Results are workload-dependent. The latest paired run aligns file-data durability by requesting OpenSSH fsync before close, but does not fully equate parent-directory namespace durability; the sample was noisy. Large uploads have been competitive in some runs, while downloads and metadata-heavy operations remain workload-sensitive. No universal superiority or production SLO is claimed.

See [BENCHMARKS.md](../BENCHMARKS.md), especially section 27.

## Explicitly deferred

- Multi-process or multi-replica shared writable account volumes.
- Concurrent SFTP daemon and standalone FUSE ownership.
- Production writable-FUSE enablement before target-host acceptance and separate approval.
- Couchbase Lite removal before account persistence moves to a replacement store.
- Formal production performance SLOs before target-hardware capacity/soak evidence.
- Preceding-release rollback rehearsal/tooling and full OCI layer/config byte-for-byte reproducibility.

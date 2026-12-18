# v-sftp

> **A self-hosted SFTP service with isolated accounts and a deliberately bounded storage architecture.**
>
> Project website: [v-sftp](https://zharia.github.io/v-sftp/) · [Benchmark register](https://zharia.github.io/v-sftp/benchmarks.html) · [Domain ontology](https://zharia.github.io/v-sftp/ontology.html)

[![Core CI](https://github.com/zharia/v-sftp/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/zharia/v-sftp/actions/workflows/ci.yml)
[![SFTP integration](https://github.com/zharia/v-sftp/actions/workflows/integration.yml/badge.svg?branch=main)](https://github.com/zharia/v-sftp/actions/workflows/integration.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
![Go 1.27.5](https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white)

**Release posture: not approved for production distribution.** The supported Linux amd64, single-process SFTP implementation and repository acceptance suite are complete. Legal, independent security, backup-governance and target-environment release gates remain open. See [Production go-live](docs/PRODUCTION_GO_LIVE.md).

## What it is

v-sftp is a Go SSH/SFTP server for controlled file exchange. It provides password and SSH public-key authentication, isolated per-account virtual roots, explicit read/list/write/delete permissions, operational diagnostics and a storage engine designed around staged publication.

The runtime has two distinct persistence responsibilities:

- **Couchbase Lite C 4.1.3** stores account and authentication records.
- **CompactFS** stores per-account filesystem metadata and file content. Each account volume uses bbolt namespace metadata, immutable local chunk objects and recoverable raw-writeback state.

SFTP and Linux FUSE use the same CompactFS account volumes. Couchbase Lite is not the filesystem data plane. SQLite and PostgreSQL are not runtime backends; optional legacy import tools are not part of fresh production provisioning.

## Architecture

```text
SFTP clients ── SSH/SFTP ── v-sftp daemon
                               │
                    authentication + policy
                               │
                     per-account virtual root
                               │
                      CompactFS volume manager
                               │
                  per-account metadata + chunks

             Couchbase Lite: account/authentication only
```

### Storage and write semantics

- Each account has an isolated CompactFS volume beneath `FILESYSTEM_STORAGE_DIR`.
- Writes are staged privately; successful close publishes the complete replacement atomically.
- Sync persists recoverable staged state but does not publish the new namespace entry.
- Existing readers retain a stable view across replacement and unlink.
- Sparse files, random-offset writes, append, truncate and directory operations are supported within the documented semantics.
- One daemon process owns the account database and filesystem volumes at a time. Standalone FUSE, backup/restore and the daemon must hand off ownership; concurrent processes or writable replicas are unsupported.
- Durability is bounded by fsync semantics and the host filesystem/device honouring flushes. No unconditional hardware power-loss guarantee is made.

See [storage architecture and benefits](docs/FEATURES_AND_BENEFITS.md), [FUSE semantics](docs/COUCHBASE_FUSE.md), and [backup/restore](docs/BACKUP_RESTORE.md).

## Capabilities

| Area | Current implementation |
|---|---|
| Protocol | SSH / SFTP; OpenSSH interoperability acceptance |
| Authentication | Password (bcrypt) and SSH public key |
| Isolation | Per-account virtual roots and independent CompactFS volumes |
| Permissions | Read, list, write and delete |
| Filesystem | CompactFS metadata, immutable chunks, staged publication and recovery |
| Accounts | Couchbase Lite account documents and transactional username/ID indexes |
| Administration | Daemon-owned CLI, optional TUI, local Unix-socket protocol and stdio MCP adapter |
| Operations | Liveness/readiness, structured logs, private Prometheus metrics, diagnostics |
| Backup | Quiesced cold backup, optional age encryption, checksum verification and restore |
| Deployment | Linux amd64 Debian package and OCI image; single-replica Kubernetes profile |
| FUSE | Linux kernel-mounted CompactFS adapter; repository acceptance passed, target-host approval remains separate |

## Quick start

### Requirements

- Linux amd64 for the supported build and package profile.
- Go 1.27.5 and CGo for source builds.
- C compiler and Couchbase Lite C 4.1.3 headers/runtime.
- A service-owned host-key path and private writable data directories.

CI and package workflows provision the pinned Couchbase Lite native dependency. Its Community binary has separate distribution restrictions; do not redistribute a bundled image or package until the written clearance described in [the dependency/security review](docs/DEPENDENCY_SECURITY_REVIEW.md) is obtained.

### Configure

Create an optional `.env` file, or provide equivalent process environment variables (process environment takes precedence):

```dotenv
STORAGE_DB_DIR=./data/storage
STORAGE_DB_NAME=v-sftp
FILESYSTEM_STORAGE_DIR=./data/filesystems
LISTEN_ADDR=0.0.0.0:2022
HEALTH_ADDR=127.0.0.1:8081
HOST_KEY_PATH=./data/host_key
LOG_PATH=./logs/sftp.log
LOG_LEVEL=info
FILESYSTEM_MAX_OPEN_VOLUMES=32
FILESYSTEM_RAW_CACHE_BYTES=4194304
SFTP_UMASK=022
ADMIN_SOCKET_PATH=./data/admin.sock
```

### Build and run

```sh
go mod download
go build -o v-sftp .
./v-sftp
```

The default SSH/SFTP listener is `0.0.0.0:2022`. Choose a network binding and firewall policy appropriate to the deployment. The health endpoint defaults to loopback; do not expose administrative or metrics surfaces publicly.

## Administration and automation

The daemon is the sole authority for account mutations. The CLI, TUI and MCP adapter communicate over the permission-restricted local Unix socket; they do not open the account database independently.

```sh
v-sftp --json capabilities
v-sftp status
v-sftp doctor
v-sftp users list
v-sftp connections list
v-sftp logs tail --lines 50
```

For the optional terminal UI, run `v-sftp tui` alongside the daemon. For a local MCP host, configure the stdio adapter with `v-sftp mcp serve` and the correct `ADMIN_SOCKET_PATH`. Password creation through MCP places the password in tool arguments; use only a trusted local MCP host and prefer public-key provisioning.

Detailed references: [admin protocol](docs/ADMIN_CONTROL_PROTOCOL.md), [CLI/agent operations](docs/AGENT_OPERATIONS.md), [health checks](docs/HEALTH_CHECKS.md), and [troubleshooting](docs/OPERATIONS_TROUBLESHOOTING.md).

## Deployment and recovery

The supported deployment profile is one Linux amd64 v-sftp process with one persistent data volume containing:

1. Couchbase Lite account database;
2. all CompactFS account-volume directories;
3. SSH host private key.

The Kubernetes profile is a single replica with a `Recreate` strategy. Shared writable multi-replica storage is unsupported. Container and disposable-kind CI validate non-root startup, persistence and cold PVC backup/restore; production CSI, network policy, secrets and target-hardware acceptance remain operator responsibilities.

Backups are cold snapshots: stop the service and FUSE owner, include all three components, protect the archive, and test restoration. Encrypted backups use an age recipient; escrow of the private identity, off-host destination, retention, access controls, RPO and RTO are operator-owned release gates.

- [Kubernetes deployment guide](deploy/kubernetes/README.md)
- [Backup and restore runbook](docs/BACKUP_RESTORE.md)
- [Packaging and release procedure](docs/PACKAGING.md)
- [Production go-live checklist](docs/PRODUCTION_GO_LIVE.md)

## FUSE

On Linux, `v-sftp mount-fuse` mounts one account's CompactFS volume. The daemon and FUSE mount are mutually exclusive owners; stop one before starting the other. The historical `mount-couchbase-fuse` command is a compatibility alias only.

The kernel-mounted writable FUSE acceptance exercises actual create/write, fsync-before-release visibility, atomic release publication, open-inode snapshots, sparse extension, truncate, rename, unlink and remount persistence. Repository-level functional qualification has passed. **Production use remains separately gated** on the intended host kernel, FUSE helper, service identity, mount options and security policy. FUSE is not required for SFTP GA.

## Performance and benchmarks

The project maintains storage microbenchmarks and paired end-to-end SFTP comparisons against OpenSSH. The latest paired throughput run aligns the file-data durability boundary by requesting OpenSSH's fsync extension before close; v-sftp's successful close already performs its durable staged publication. The benchmark does not fully equate parent-directory namespace durability, and the latest sample was noisy. It is not evidence of a universal throughput advantage.

Large uploads were competitive in some paired runs; downloads and small/metadata-heavy operations have shown workload-dependent gaps. No production SLO or general superiority claim is made. Read [BENCHMARKS.md](BENCHMARKS.md), especially section 27, and the [performance architecture audit](docs/PERFORMANCE_ARCHITECTURE_AUDIT.md).

## Development and validation

Fast local checks:

```sh
go test -short ./...
go vet ./...
go build ./...
```

Focused checks:

```sh
go test -count=1 ./internal/storage/compactfs
go test -tags=integration -count=1 ./...
```

Kernel FUSE acceptance requires Linux, `/dev/fuse`, `fusermount3` and the dedicated `fuseacceptance` build tag. Benchmarks and host-dependent acceptance run in dedicated workflows rather than the default unit gate. See [test strategy](docs/TESTING.md).

### Current repository validation

The final documentation/implementation baseline for this workstream is recorded in [the current status register](docs/workstreams/storage-adapter-status.md). The latest completed validation batch reports PASS for core/race/vet/build, SFTP integration and recovery, Debian packaging, dependency/security scan, Kubernetes schema, live Kubernetes PVC restore, kernel-mounted FUSE, paired SFTP throughput harness and hardened container acceptance. The throughput sample is explicitly noisy and is not a performance gate.

## Project status and governance

- **Implemented and repository-validated:** supported Linux amd64 single-process SFTP implementation and its repository acceptance suite.
- **Not yet approved for production:** written Couchbase Lite Community binary distribution clearance, independent third-party security review and risk acceptance, off-host backup/key custody/retention/RPO/RTO approval, production CSI/storage-class restore rehearsal, representative target-hardware soak/capacity, and release-owner version/tag/sign-off.
- **Optional separate gate:** target-host writable FUSE acceptance if FUSE is to be enabled.
- **Explicitly deferred:** preceding-release rollback rehearsal/tooling, full OCI layer/config byte-for-byte reproducibility, multi-process/multi-replica shared writable storage, and formal production performance SLOs.

The consolidated status and evidence are maintained in [the storage-adapter status register](docs/workstreams/storage-adapter-status.md). The engineering audit is a pointer to that canonical register; the release checklist remains authoritative for go-live decisions.

## Documentation map

| Document | Purpose |
|---|---|
| [Architecture and benefits](docs/FEATURES_AND_BENEFITS.md) | Product scope and design |
| [Domain ontology](docs/ONTOLOGY.md) | OWL 2/RDF vocabulary, SHACL constraints and JSON-LD context |
| [Roadmap](ROADMAP.md) | Current scope and deferred work |
| [Workstream status](docs/workstreams/storage-adapter-status.md) | Canonical implementation and CI evidence |
| [Engineering audit](docs/WORKSTREAM_AUDIT.md) | Audit entry point and evidence navigation |
| [Production checklist](docs/PRODUCTION_GO_LIVE.md) | Release gates and approval |
| [Dependency/security review](docs/DEPENDENCY_SECURITY_REVIEW.md) | Native licence risk, CVE triage and threat boundaries |
| [Testing strategy](docs/TESTING.md) | Test tiers and acceptance interpretation |
| [Benchmarks](BENCHMARKS.md) | Methodology and measured results |
| [Operations runbook](docs/OPERATIONS_TROUBLESHOOTING.md) | Monitoring and troubleshooting |
| [Backup/restore](docs/BACKUP_RESTORE.md) | Cold snapshot and recovery |
| [CLI/agent guide](docs/AGENT_OPERATIONS.md) | Automation and administration |
| [Kubernetes guide](deploy/kubernetes/README.md) | Supported deployment profile |

## Licence

MIT. See [LICENSE](LICENSE).

# v-sftp — capabilities, engineering progress and benefits

v-sftp is an open-source, self-hosted SFTP service written in Go. It keeps the familiar SSH File Transfer Protocol at the boundary while allowing the operator to choose conventional filesystem storage or a SQL-backed virtual filesystem.

This document describes what the project provides, why the design matters, and where implementation must still be distinguished from production acceptance.

## The proposition

Secure file exchange should not require surrendering custody of data to an opaque managed platform. v-sftp is designed to be run on infrastructure selected and controlled by its operator.

The practical proposition is simple:

- Keep the SFTP clients, scripts and automation already in use.
- Isolate accounts behind per-user virtual roots and explicit permissions.
- Choose host filesystem storage or database-backed storage.
- Operate SQLite or PostgreSQL using familiar backup, monitoring and administration practices.
- Deploy as a conventional process, a hardened container, or a single-replica Kubernetes workload.
- Inspect the implementation, test strategy and production gates rather than relying on marketing assurances.

## Capabilities

### Protocol and identity

- SSH transport and standard SFTP operations.
- Password authentication using bcrypt password hashes.
- SSH public-key authentication.
- Per-user virtual filesystem roots.
- Explicit read, list, write and delete permissions.
- Host-key persistence so clients can recognise the service identity across restarts.

### Storage choices

**Filesystem backend**
- Uses ordinary host directories and files.
- Keeps data accessible to existing filesystem tools and backup systems.
- Roots filesystem operations beneath the configured base directory.

**Database backend**
- Supports SQLite and PostgreSQL.
- Stores virtual directory entries and file metadata in SQL.
- Stores file content in independently addressable chunks rather than requiring every file to be handled as one monolithic in-memory object.
- Supports bounded range reads and targeted chunk updates.
- Stages writes separately from the published file state.
- Publishes a completed file atomically when the write handle closes successfully.

The storage backend is selected for the service deployment. Changing the backend setting does not migrate existing files.

### Linux database FUSE

The Linux FUSE adapter exposes an account's database-backed virtual root as a local mount. Its implemented operation set includes metadata lookup, directory listing, chunk-backed reads, staged writes, read-your-writes, append handling with stale-writer rejection, truncate and extension, metadata updates, directory operations, rename/replacement, and exclusive-create reservations.

FUSE remains a separately gated capability. Host-level mounted acceptance, forced-unmount recovery, concurrent SFTP/FUSE workloads and other lifecycle checks must be completed before writable FUSE is treated as production-approved. It is not enabled inside the standard SFTP container.

### Operations and deployment

- HTTP `/livez` liveness endpoint.
- HTTP `/readyz` readiness endpoint, with database or filesystem-root checks appropriate to the selected backend.
- Separate liveness and readiness semantics: a temporary database outage should remove the instance from service without automatically causing a process restart.
- Graceful SIGINT/SIGTERM handling: stop accepting new sessions, mark readiness false, drain active sessions for a bounded interval, then close remaining transports.
- Multi-stage OCI image build, non-root runtime user, read-only root filesystem compatibility, dropped Linux capabilities and minimal runtime permissions.
- Multi-architecture image workflow configured for GHCR publication on main and version tags.
- Kustomize Kubernetes base deployment and PostgreSQL overlay.
- Persistent volume for service state and SSH host identity.
- Startup, liveness and readiness probes.
- Single-replica deployment profile with a Recreate strategy while shared-writer and host-key coordination remain gated.

### Administration and agent integration

The administration workstream adds a daemon-owned management plane intended to make the service operable by both people and automation without creating a second database authority.

- **Interactive administration TUI:** service overview, credential-free user inventory, active SSH connections, recent logs, staged permission editing, and account creation.
- **Operational CLI:** version and capability discovery, service status, doctor checks, configuration inspection, storage diagnostics, connection inventory, log tailing, and account administration.
- **Machine-readable output:** versioned JSON envelopes with request correlation and structured errors; human diagnostics remain on standard error.
- **Local management protocol:** bounded, versioned requests over a permission-restricted Unix socket. Linux mutation attribution uses kernel peer credentials, not a caller-supplied actor name.
- **MCP adapter:** stdio JSON-RPC tools for account administration and read-only storage diagnostics. The adapter is a client of the daemon and never opens the database itself.
- **Retry safety:** caller request IDs allow identical mutation retries to replay the original result during the daemon lifetime; reusing an ID with different content is rejected.

Account mutations require confirmation in the CLI or MCP adapter. Passwords supplied to the CLI are read from standard input rather than command-line arguments. MCP password creation necessarily places the password in tool arguments, so it should be used only with a trusted local MCP host that protects tool arguments and transcripts. Disabling an account prevents future authentication; it does not terminate already-established SSH transports.

The administration and agent integration is now part of `main`. It is available in builds from the current source tree; it is not, by that fact alone, a separately approved production release. See the [agent operations guide](AGENT_OPERATIONS.md) and [local management protocol](ADMIN_CONTROL_PROTOCOL.md).

## Why these choices matter

| Benefit | Practical consequence |
|---|---|
| Data custody | Keep files, database, host keys and backups within infrastructure you control. |
| Less platform dependence | Use a focused SFTP service instead of adopting a much larger managed transfer platform for a narrow requirement. |
| Client compatibility | Retain existing SFTP clients, scheduled jobs, scripts and integration tooling. |
| Operational familiarity | Use filesystem tools, SQLite or PostgreSQL rather than introducing an opaque storage dependency. |
| Account separation | Give each account a virtual root and explicit permissions instead of relying on informal shared-directory discipline. |
| Bounded data movement | Chunked payloads and range reads support targeted access without requiring whole-file buffering. |
| Safer publication | Staged writes keep incomplete replacements separate from the currently published file. |
| Deployment choice | Run from source, in a container, or as a Kubernetes workload. |
| Inspectability | Architecture, test tiers, operational semantics and release gates are documented in the repository. |

## Engineering status

Implemented does not mean production-approved. The current project posture is **not approved for production** until the relevant release gates are closed with evidence for the exact release candidate.

| Area | Implementation status | Acceptance boundary |
|---|---|---|
| Core SFTP service and authentication | Implemented | Continue protocol interoperability and security acceptance |
| Filesystem backend | Implemented | Complete adversarial confinement and platform acceptance |
| SQLite and PostgreSQL storage | Implemented | Complete cross-process lease, crash-recovery and parity gates |
| Chunked I/O and staged publication | Implemented | Complete failure-injection and concurrent-writer evidence |
| Health and readiness endpoints | Implemented | Extend operational monitoring and deployment acceptance |\n| CLI, TUI, local management protocol and MCP adapter | Implemented on development workstream | Complete security review and release integration before general availability |\n| Storage diagnostics | Implemented on development workstream | Validate against supported deployment profiles and document remediation boundaries |
| Graceful process shutdown | Implemented | Verify under real client/session and active-write termination |
| OCI container | Build validated in CI | Publish and verify release images from main/tags |
| Kubernetes manifests | Schema-validated in CI | Live-cluster install, upgrade, rollback and PVC restore acceptance |
| Writable Linux FUSE | Implemented, experimental | Host-level lifecycle and concurrency acceptance |
| Horizontal scaling | Not enabled | Requires cross-process PostgreSQL lease/reaper/recovery and shared host-key coordination |

## Deployment profiles

### Local or conventional host

Build with Go 1.25.0 or later, configure the service through environment variables or the supported `.env` file, choose a storage backend, and run the binary. The health listener defaults to loopback.

### Container

The repository includes a multi-stage Dockerfile. The runtime uses an unprivileged UID/GID 10001 and keeps application state beneath `/var/lib/v-sftp`. The image build is exercised in CI. GHCR publication is configured for main and version tags; a configured workflow is not, by itself, evidence that a package has already been published.

### Kubernetes

The Kustomize base is a single-replica deployment using a persistent volume and a ClusterIP service. The health listener is reachable by kubelet but is not exposed through the Service. The PostgreSQL overlay uses a Secret for the connection string.

The base profile deliberately does not enable horizontal scaling. PostgreSQL support alone does not establish safe multi-instance operation. FUSE is not enabled in the SFTP Pod.

See [Kubernetes deployment](../deploy/kubernetes/README.md), [health checks](HEALTH_CHECKS.md), [database FUSE](DATABASE_FUSE.md), [test strategy](TESTING.md), and the [production go-live checklist](PRODUCTION_GO_LIVE.md).

## The larger benefit

Infrastructure is most useful when its operators can understand it, host it, recover it and change it. v-sftp is an attempt to make one unglamorous but essential piece of digital infrastructure more tractable: secure file exchange under the operator's own control.

The achievement is not merely another SFTP daemon. It is the combination of a familiar protocol, explicit identity boundaries, two storage models, a chunk-oriented database data path, staged publication, a local FUSE integration, health semantics, graceful shutdown and a hardened deployment route—all accompanied by an explicit account of what remains to be proven.

That is the standard worth being proud of: useful capability, visible engineering, and honest operational boundaries.

# v-sftp

> **Project website:** [v-sftp — Keep the protocol. Choose the storage.](https://zharia.github.io/v-sftp/)
>
> **Production status:** not yet approved for production. Track the release gates in the [production go-live checklist](docs/PRODUCTION_GO_LIVE.md). See [health and liveness probes](docs/HEALTH_CHECKS.md) for service monitoring, the [operations troubleshooting runbook](docs/OPERATIONS_TROUBLESHOOTING.md) for recovery procedures, and [agent and CLI operations](docs/AGENT_OPERATIONS.md) for automation.
>
> Explore [capabilities, engineering progress and benefits](docs/FEATURES_AND_BENEFITS.md), [installation and distribution](docs/PACKAGING.md), [operations and recovery](docs/OPERATIONS_TROUBLESHOOTING.md), [Kubernetes deployment](deploy/kubernetes/README.md), [CompactFS FUSE support](docs/COUCHBASE_FUSE.md), [health and liveness probes](docs/HEALTH_CHECKS.md), [agent and CLI operations](docs/AGENT_OPERATIONS.md), [architecture](https://zharia.github.io/v-sftp/#architecture), [capabilities](https://zharia.github.io/v-sftp/#capabilities), [storage model](https://zharia.github.io/v-sftp/#storage), [operations guide](https://zharia.github.io/v-sftp/#operations), and [engineering roadmap](https://zharia.github.io/v-sftp/#roadmap). Read the current [unreleased release notes](docs/RELEASE_NOTES.md) for the supported profile, acceptance evidence and remaining release gates.

<p align="center">
  <strong>A practical, self-hosted SFTP service — with a database at its heart.</strong>
</p>
<p align="center">Secure file transfer, isolated user spaces, and an embedded CompactFS storage engine.</p>
<p align="center">
  <a href="https://github.com/zharia/v-sftp/actions/workflows/ci.yml"><img alt="Core CI" src="https://github.com/zharia/v-sftp/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml"><img alt="Storage benchmarks" src="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml/badge.svg?branch=main"></a>
  <img alt="Go 1.25.0+" src="https://img.shields.io/badge/Go-1.27.5-00ADD8?logo=go&logoColor=white">
  <img alt="MIT License" src="https://img.shields.io/badge/License-MIT-blue.svg">
</p>

---

## What is v-sftp?

**v-sftp is a lightweight, self-hosted SFTP server written in Go.** It gives teams and applications a straightforward way to exchange files over the established SSH File Transfer Protocol, while retaining control over identity, permissions, and data storage.

It supports password and SSH public-key authentication, isolated per-user virtual roots, and an embedded CompactFS filesystem. CompactFS stores per-account namespace metadata and file chunks; Couchbase Lite remains the account/authentication store; both SFTP and Linux FUSE use CompactFS for filesystem data.

v-sftp is deliberately focused: a dependable SFTP boundary and a sound storage foundation, without requiring a sprawling platform or proprietary storage service.

## Why it matters

File transfer is infrastructure, but infrastructure should not become a tax on every team that needs it. v-sftp aims to make controlled file exchange easier to deploy, understand, and operate.

- **Your infrastructure, your rules.** Self-host the service and retain control over the database, host keys, network exposure, and operational policies.
- **A familiar protocol.** Use the broad ecosystem of SFTP clients and automation already deployed in production.
- **Clear user boundaries.** Each account receives an isolated virtual root and an explicit permission set.
- **Embedded object storage.** CompactFS stores filesystem metadata and immutable file chunks locally, without a separate storage service.
- **Measured engineering.** Storage performance is benchmarked independently, with methodology and trade-offs documented.

## A small contribution to a better world

The world does not need another opaque file-transfer platform that turns a simple exchange of data into a dependency on somebody else's cloud.

Useful infrastructure is infrastructure people can inspect, host, repair, and improve. By making secure file exchange easier to self-host, and by keeping file metadata and payloads together in an embedded object store, v-sftp can help organisations retain custody of their information, reduce unnecessary platform dependence, and make better use of systems they already understand.

That is a modest ambition, but a consequential one: **more control over data, fewer needless dependencies, and dependable tools operated close to the people and services that need them.**

## Capabilities

| Area | Current capability |
|---|---|
| Protocol | SSH / SFTP |
| Authentication | Password (bcrypt) and SSH public key |
| User isolation | Per-user virtual filesystem root |
| Permissions | Read, list, write, and delete permission bits |
| Filesystem persistence | CompactFS account volumes (bbolt metadata + immutable local chunks) |
| Account persistence | Couchbase Lite account documents |
| File layout | Fixed-size CompactFS chunks with bbolt namespace metadata |
| Writes | Staged writes and atomic publication on successful close |
| Operations | Environment-based configuration, rotating logs, liveness and readiness probes |
| Container / Kubernetes | Non-root OCI image, Kustomize deployment, persistent state, probes and graceful shutdown |
| Linux FUSE | CompactFS-backed mount sharing the SFTP account volumes |

### Storage at a glance

```text
                     SFTP clients
                          |
                    SSH / SFTP server
                          |
                 Authentication + users
                          |
                 Per-user virtual root
                          |
                 CompactFS volume manager
                          |
                 Per-account CompactFS
                 metadata + immutable chunks

       Couchbase Lite account documents
```

CompactFS is the standard SFTP filesystem engine. It stores each account's namespace metadata, immutable chunk objects and recoverable raw-writeback data under `FILESYSTEM_STORAGE_DIR`. Couchbase Lite is retained for account/authentication records. Production opens use Full Sync, and account creation/updates commit the account document, username index and ID sequence in one transaction. Linux FUSE and SFTP share the same CompactFS account volumes. The SFTP data plane does not read or write the Couchbase filesystem. Production is provisioned from a clean account store and empty filesystem volumes; seeded development data is disposable and no legacy-data migration is part of the supported production workflow.

## Getting started

### Requirements

- Go **1.25.0** or later.
- An optional `.env` configuration file, or equivalent process environment variables.
- Couchbase Lite C native runtime and development headers for the account database (provisioned by the CI/package build).
- A C compiler and CGo enabled for source builds.
- A host key path writable by the service.

### 1. Configure

Create a .env file in the working directory:

```dotenv
STORAGE_DB_DIR=./data/storage
STORAGE_DB_NAME=v-sftp
FILESYSTEM_STORAGE_DIR=./data/filesystems
LISTEN_ADDR=0.0.0.0:2022
HEALTH_ADDR=127.0.0.1:8081
HOST_KEY_PATH=./data/host_key
LOG_PATH=./logs/sftp.log
LOG_LEVEL=info
# Maximum retained account volumes (default: 32)
FILESYSTEM_MAX_OPEN_VOLUMES=32
# Raw writeback cache per account volume (default: 4 MiB)
FILESYSTEM_RAW_CACHE_BYTES=4194304
# POSIX creation umask for SFTP uploads and directories (default: 022)
SFTP_UMASK=022
```

The application loads .env when present; process environment variables can be used directly and take precedence over values loaded from the file.

### 2. Build and run

```sh
go build -o v-sftp .
./v-sftp
```

Or run directly from source:

```sh
go run .
```

Launch the optional administrative terminal interface with:

```sh
go run . tui
```

The TUI reads the configured health endpoint and database, displaying liveness/readiness, live active transport count (through a permission-restricted local control socket), listener and storage configuration, and a credential-free user inventory. It does not start or stop the SFTP daemon; run it alongside an already-running server. The daemon creates `./data/admin.sock` by default with mode `0600`; set `ADMIN_SOCKET_PATH` on both processes to use another path. Its parent directory is canonicalised and must not be group/world-writable. An existing active socket or non-socket path is never replaced; a confirmed stale Unix socket is removed only after its inode identity is rechecked. The local log viewer reads at most the latest 256 KiB and returns at most 200 lines (the TUI requests 100); it does not expose the entire rotating log history. Press `1` for the overview, `2` for users (`a` adds an account; press `m` in the form to switch between public-key and password authentication (password entry is masked and requires at least 12 characters); public-key accounts use a local OpenSSH public-key file; initial permissions are read + list; ↑/↓ selects an account; `d` requests enable/disable; `p` opens the permission editor, where `r`/`l`/`w`/`x` toggle read/list/write/delete; `y` saves and `n` cancels), `3` for active SSH connections (username, remote address and connection start time), `4` for the latest 100 log lines (`f` cycles all/error/warn/info filters), `r` to refresh, or `q` to exit.

### Local management protocol

The daemon owns account administration. The CLI and TUI communicate with it through the versioned, permission-restricted Unix socket; neither client independently opens or updates the Couchbase Lite account store. The protocol exposes credential-free user inventory and account mutations, uses Linux kernel peer credentials for mutation attribution, and emits daemon-side audit events. The CLI, TUI and MCP adapter share this authority rather than opening the database independently. See [the protocol specification](docs/ADMIN_CONTROL_PROTOCOL.md) for envelopes, operations, bounds, idempotency and compatibility, and the [agent operations guide](docs/AGENT_OPERATIONS.md) for command examples, JSON output, capabilities discovery and MCP setup.

### Model Context Protocol (MCP)

Run the stdio adapter as a child process of a local MCP host:

```json
{
  "mcpServers": {
    "v-sftp": {
      "command": "/absolute/path/to/v-sftp",
      "args": ["mcp", "serve"],
      "env": {
        "ADMIN_SOCKET_PATH": "/absolute/path/to/data/admin.sock"
      }
    }
  }
}
```

The adapter implements MCP JSON-RPC over newline-delimited standard input/output. It supports `initialize`, `ping`, `tools/list`, and `tools/call`. Diagnostics are written to standard error; standard output is reserved for protocol messages. The daemon must already be running and its local administrative socket must be accessible to the MCP process.

Available tools:
- `users_list`, `users_get`
- `users_set_enabled`
- `users_set_permissions`
- `users_create_public_key`
- `users_create_password`
- `storage_status`, `storage_inspect` (read-only diagnostics)

Every mutation requires `confirm: true`. Permission replacement uses the complete bitset (read=1, list=2, write=4, delete=8). The adapter never accesses the database directly and returns no password hashes, public keys, or filesystem paths.

**Credential handling:** password creation necessarily places the password in the MCP tool arguments. Use it only with a trusted local MCP host that protects tool arguments, logs, and conversation transcripts. Prefer public-key creation where possible. MCP itself does not provide a universal secret-input channel. The MCP server inherits the operating-system identity and socket permissions of its parent process; it does not add remote authentication or elevate privileges.

### Account administration CLI

Account operations are sent to the daemon-owned management service over the local Unix socket. The CLI does not open the service database.

```sh
v-sftp users list
v-sftp users get 42
v-sftp users disable 42 --yes
v-sftp users enable 42 --yes
v-sftp users permissions 42 --permissions r,l --yes
v-sftp users create --username alice --display-name "Alice Example" --group staff --public-key-file ./alice.pub --yes
read -rsp 'Initial password: ' password; printf '
'; printf '%s' "$password" | v-sftp users create --username bob --display-name "Bob Example" --group staff --password-stdin --yes; unset password
```

Permission letters are `r`ead, `l`ist, `w`rite and delete (`x`); `none` revokes all four. Creation defaults to read+list. Passwords are accepted only through standard input, never as command-line arguments or environment-derived CLI flags. Public keys are read from a bounded file. Account changes prompt on a terminal; automation must explicitly pass `--yes`. Disablement and permission changes affect new authentication/session setup; established SFTP sessions retain their account snapshot until disconnected. For immediate revocation, terminate the affected session or restart the daemon.

Pass `--request-id ID` to bind a mutation to a caller-generated idempotency key. Reuse the same ID and identical command when retrying after an interrupted response; use a new ID for a different operation. Combine this with `--json` for machine-readable success and error envelopes. Request IDs are echoed in the CLI response.

### Command-line administration

The non-interactive CLI is intended for operators and automation. It shares the daemon's local administrative socket for connection telemetry and log retrieval; it does not access the database directly.

```sh
./v-sftp --json capabilities
./v-sftp --json status
./v-sftp doctor
./v-sftp config show
./v-sftp connections list
./v-sftp connections count
./v-sftp logs tail --lines 50
./v-sftp service health
./v-sftp service readiness
```

Global `--json` (or `--output json`) may appear before or after the command. JSON mode emits a single versioned envelope on stdout with a request ID, success flag, data, and structured error. Exit code 0 means the command completed and reported a healthy result; 2 indicates invalid arguments, unavailable control endpoints, or an unhealthy service. `capabilities` advertises the supported command surface and schema version.

`config show` exposes only an allowlist of non-secret settings; database DSNs, credentials, host-key material, and environment contents are never printed. `doctor` checks address syntax and service/control-channel reachability without mutating the service. Connection and log queries use the permission-restricted Unix socket configured by `ADMIN_SOCKET_PATH`.

User administration is performed through the daemon's versioned local management socket. The daemon owns the account store; the CLI and TUI never open or mutate the database directly.

Storage diagnostics are exposed through `v-sftp storage status`, `v-sftp storage inspect`, `doctor`, and the MCP read-only tools `storage_status` / `storage_inspect`. They report Couchbase Lite account-store health separately from CompactFS filesystem-volume health. They do not expose file contents or perform staging cleanup.

The default listener is 0.0.0.0:2022. Choose an address appropriate to your network and firewall configuration.

### 3. Filesystem persistence

The SFTP service uses CompactFS by default. Each account receives an isolated CompactFS volume under `FILESYSTEM_STORAGE_DIR` (default `./data/filesystems`), containing a bbolt metadata database, immutable local chunk objects and a recoverable raw-writeback cache. The daemon opens a volume lazily on the account's first session and retains it for the daemon lifetime, sharing it across that account's concurrent SFTP sessions. The manager retains opened volumes until shutdown and enforces `FILESYSTEM_MAX_OPEN_VOLUMES` (default `32`). When the limit is reached, new accounts fail closed with an actionable error rather than allowing unbounded database/cache/file-descriptor growth. Increase the limit only after measuring memory and file-descriptor headroom; restart the daemon to release retained volumes. Idle-volume eviction is intentionally not implemented because safe eviction requires session-scoped volume leases. `STORAGE_DB_DIR` and `STORAGE_DB_NAME` identify the Couchbase Lite account database; they no longer select the SFTP filesystem backend.

Couchbase Lite is required only for account/authentication records. Linux FUSE and SFTP use the same CompactFS account volumes sequentially; process locks prevent simultaneous ownership. The historical `mount-couchbase-fuse` command is retained as a compatibility alias for `mount-fuse`; it no longer accesses Couchbase filesystem data. Backups must include both the account database and the complete CompactFS directory tree.

## Container and Kubernetes deployment

A non-root OCI image and Kustomize deployment are provided. The supported initial profile is a single replica with one persistent volume containing the Couchbase Lite account database, CompactFS account volumes, and SSH host key. Horizontal scaling remains disabled pending multi-process storage and host-key acceptance. See the [Kubernetes deployment guide](deploy/kubernetes/README.md).

## User accounts and permissions

User records are stored as Couchbase Lite account documents. Account IDs, username indexes and the sequence counter are committed transactionally. Filesystem metadata and payload chunks are stored separately by CompactFS. Password hashes remain bcrypt hashes; public keys are stored in OpenSSH authorized-key form.

The main fields include username, display and group names, bcrypt password hash, optional OpenSSH public key, permissions, and disabled status. Filesystem volumes are isolated by account ID in CompactFS; no host root path is stored in the account record.

| Value | Permission |
|---:|---|
| 1 | Read |
| 2 | List |
| 4 | Write |
| 8 | Delete |

Combine values to grant multiple permissions. For example, 7 grants read, list, and write.

Create accounts through the daemon-owned management interface:

```sh
v-sftp users create --username alice --display-name "Alice Doe" --group default --public-key-file ./alice.pub --permissions r,l,w
printf '%s' "$SFTP_PASSWORD" | v-sftp users create --username bob --display-name "Bob Doe" --group default --password-stdin --permissions r,l,w
```

CompactFS volumes are isolated by account ID. Do not write account documents directly; the account store maintains username indexes and monotonic IDs transactionally.

### Production provisioning

Production deployments start with an empty Couchbase Lite account store and empty CompactFS filesystem root. Create accounts through the daemon-owned CLI, TUI or administrative API. All existing repository seed data is development-only and may be discarded; legacy SQL/account/filesystem migration is not a production requirement.

## Configuration reference

| Variable | Default | Purpose |
|---|---|---|
| LISTEN_ADDR | 0.0.0.0:2022 | SSH/SFTP listen address |
| HOST_KEY_PATH | ./data/host_key | SSH host private-key path |
| STORAGE_DB_DIR | ./data/storage | Couchbase Lite account database directory |
| STORAGE_DB_NAME | v-sftp | Couchbase Lite account database name |
| FILESYSTEM_STORAGE_DIR | ./data/filesystems | CompactFS account-volume root |
| FILESYSTEM_MAX_OPEN_VOLUMES | 32 | Maximum account volumes retained by one daemon |
| FILESYSTEM_RAW_CACHE_BYTES | 4194304 | Raw writeback cache capacity per account volume (4 MiB) |
| SFTP_UMASK | 022 | POSIX permission mask applied to newly created SFTP files and directories |
| LOG_PATH | ./logs/sftp.log | Rotating log file |
| LOG_LEVEL | info | info or debug |
| ADMIN_SOCKET_PATH | ./data/admin.sock | Local administrative control socket (Unix domain socket) |

The server creates required account-database, CompactFS, and log directories as needed. The account database and CompactFS storage roots must remain private (`0700`); startup fails closed if an existing root is group/world accessible. The admin socket parent must not be group/world-writable and the socket itself is `0600`. Host private keys require `0600`. The default 32-volume limit and 4 MiB per-volume raw cache bound the configured raw-cache budget to 128 MiB; actual resident memory also includes metadata engines, object buffers and active sessions. If the configured host key does not exist, it generates one at the configured path on first run. Protect that key: changing it changes the server identity presented to SFTP clients.

## Linux FUSE mount

On Linux, `v-sftp mount-fuse` exposes the selected account's CompactFS virtual root. The standalone FUSE mount and SFTP daemon use the same per-account on-disk volume, so changes made in either mode are visible after handing ownership over. They cannot run simultaneously: the embedded Couchbase Lite and CompactFS writeback process locks enforce one owning process. Stop the SFTP daemon before mounting FUSE, and unmount FUSE before starting the daemon. Couchbase Lite is used only for account lookup. The historical `mount-couchbase-fuse` command remains as a compatibility alias and now mounts CompactFS.

Requirements, supported operations, permission semantics, consistency behaviour and kernel acceptance details are documented in [the CompactFS FUSE guide](docs/COUCHBASE_FUSE.md).

Build and mount:

```sh
go build -o v-sftp .
mkdir -p /mnt/v-sftp/alice
./v-sftp mount-fuse alice /mnt/v-sftp/alice
```

The mount runs in the foreground. Unmount from another terminal:

```sh
fusermount3 -u /mnt/v-sftp/alice
```

The daemon and mount must use the same Couchbase Lite account database and `FILESYSTEM_STORAGE_DIR`. Production uses a clean Couchbase Lite account store and empty CompactFS root. Create accounts through the daemon administration interface; no legacy filesystem migration or startup marker is required.

## Development

### Core checks

```sh
go mod download
go test -short ./...
go vet ./...
go build ./...
```

The core GitHub Actions workflow is intentionally lean: unit tests, vet and compilation. CompactFS storage-contract tests and SFTP protocol/OpenSSH interoperability live in separate workflows. Dedicated automated acceptance mounts FUSE in the Linux kernel and exercises the CompactFS-backed lifecycle; the separate FUSE workflow is a required release evidence gate. See [the test strategy](docs/TESTING.md) for exact tiers and local commands.

### Storage benchmarks

Benchmarks run in a separate workflow so a performance experiment does not delay or block mandatory correctness and build checks.

Run the Go storage benchmark suite locally:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The benchmark workflow also builds and runs lwext4: a real ext4 filesystem implementation operating on a RAM-backed block device through sector callbacks. It is not tmpfs or an in-process map.

See **[BENCHMARKS.md](BENCHMARKS.md)** for methodology, caveats, reproducible commands, and measured results.

## Roadmap

The storage-adapter implementation uses Couchbase Lite for accounts and authentication, and CompactFS for filesystem metadata and file content. SFTP and Linux FUSE share per-account volumes, with staged publication and stable reader lifetimes. Engineering findings and the trackable acceptance register are maintained in the [storage-adapter workstream audit](docs/WORKSTREAM_AUDIT.md); remaining production work is tracked in [ROADMAP.md](ROADMAP.md) and the [production go-live checklist](docs/PRODUCTION_GO_LIVE.md).

Policy engines and external storage/data-plane adapters are deliberately deferred until those foundation exit criteria are met.

See **[ROADMAP.md](ROADMAP.md)** for current priorities and acceptance criteria.

## Security and operations

- Use public-key authentication where practical and protect private keys.
- Store bcrypt password hashes, never plaintext passwords.
- Protect the SSH host key and include it in your backup and recovery plan.
- Restrict network exposure with firewall rules and an appropriate listen address.
- Back up the Couchbase Lite account database and the complete CompactFS filesystem tree together, along with the SSH host key.
- Review the roadmap before treating Couchbase Lite storage as production-ready for multi-instance deployments; lease/reclamation and broader concurrency verification remain active foundation work.

## Project structure

```text
.
├── main.go
├── handlers.go
├── store.go
├── internal/
│   ├── couchbase/       # Project-owned CGo bridge
│   └── storage/         # Storage contract, CompactFS SFTP adapter and legacy Couchbase adapter
├── cmd/migrate-accounts/ # One-time legacy SQL account importer
├── bench/
├── .github/workflows/
├── BENCHMARKS.md
└── ROADMAP.md
```

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md) for the repository's branch and workstream policy, and [WORKSTREAMS.md](WORKSTREAMS.md) for active workstreams.

Issues and improvements are welcome. Please include reproducible steps, relevant logs with secrets removed, and the environment in which the behaviour was observed.

## License

MIT — see [LICENSE](LICENSE).


**Filesystem link semantics:** regular files and directories are supported. Symbolic links and hard links are deliberately unsupported: SFTP link requests are rejected, and FUSE does not expose link creation or readlink operations. No path is resolved through a filesystem symlink.


**Metadata limitations:** SFTP and FUSE preserve regular permission bits and explicit modification/access timestamps. Reads do not automatically advance access time. UID/GID changes (`chown`) and special mode bits are unsupported; FUSE presents files as owned by the mounting service account. Directory mode and timestamp updates are supported.


**Name semantics:** names are case-sensitive and retained as supplied UTF-8 strings; no Unicode normalization is performed. Visually equivalent NFC/NFD names remain distinct. On Linux, backslash is an ordinary filename character, not a path separator.

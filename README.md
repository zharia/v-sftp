# v-sftp

> **Project website:** [v-sftp — Keep the protocol. Choose the storage.](https://zharia.github.io/v-sftp/)
>
> **Production status:** not yet approved for production. Track the release gates in the [production go-live checklist](docs/PRODUCTION_GO_LIVE.md). See [health and liveness probes](docs/HEALTH_CHECKS.md) for service monitoring, and [agent and CLI operations](docs/AGENT_OPERATIONS.md) for automation.
>
> Explore [capabilities, engineering progress and benefits](docs/FEATURES_AND_BENEFITS.md), [installation and distribution](docs/PACKAGING.md), [Kubernetes deployment](deploy/kubernetes/README.md), [Couchbase Lite FUSE support](docs/COUCHBASE_FUSE.md), [health and liveness probes](docs/HEALTH_CHECKS.md), [agent and CLI operations](docs/AGENT_OPERATIONS.md), [architecture](https://zharia.github.io/v-sftp/#architecture), [capabilities](https://zharia.github.io/v-sftp/#capabilities), [storage model](https://zharia.github.io/v-sftp/#storage), [operations guide](https://zharia.github.io/v-sftp/#operations), and [engineering roadmap](https://zharia.github.io/v-sftp/#roadmap).

<p align="center">
  <strong>A practical, self-hosted SFTP service — with a database at its heart.</strong>
</p>
<p align="center">Secure file transfer, isolated user spaces, and an embedded CompactFS storage engine.</p>
<p align="center">
  <a href="https://github.com/zharia/v-sftp/actions/workflows/ci.yml"><img alt="Core CI" src="https://github.com/zharia/v-sftp/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml"><img alt="Storage benchmarks" src="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml/badge.svg?branch=main"></a>
  <img alt="Go 1.25.0+" src="https://img.shields.io/badge/Go-1.25.0%2B-00ADD8?logo=go&logoColor=white">
  <img alt="MIT License" src="https://img.shields.io/badge/License-MIT-blue.svg">
</p>

---

## What is v-sftp?

**v-sftp is a lightweight, self-hosted SFTP server written in Go.** It gives teams and applications a straightforward way to exchange files over the established SSH File Transfer Protocol, while retaining control over identity, permissions, and data storage.

It supports password and SSH public-key authentication, isolated per-user virtual roots, and an embedded CompactFS filesystem. CompactFS stores per-account namespace metadata and file chunks; Couchbase Lite remains the account/authentication store and supports the legacy FUSE path during migration.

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

Useful infrastructure is infrastructure people can inspect, host, repair, and improve. By making secure file exchange easier to self-host, and by keeping file metadata and payloads together in an embedded document database, v-sftp can help organisations retain custody of their information, reduce unnecessary platform dependence, and make better use of systems they already understand.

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
| Linux FUSE | Legacy Couchbase Lite-backed mount; CompactFS FUSE port pending |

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
                 Storage contract
                          |
                Couchbase Lite adapter
                    /           \\
             node documents   blob store
                    \\           /
                  atomic transactions

       Couchbase Lite account documents
```

CompactFS is the standard SFTP filesystem engine. It stores each account's namespace metadata, immutable chunk objects and recoverable raw-writeback data under `FILESYSTEM_STORAGE_DIR`. Couchbase Lite is retained for account/authentication records and the legacy Couchbase FUSE mount during the transition. The SFTP data plane does not read or write the Couchbase filesystem. Existing Couchbase filesystem content must be migrated before upgrading an installation that contains user files; switching the SFTP data plane does not implicitly copy that content.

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

The TUI reads the configured health endpoint and database, displaying liveness/readiness, live active transport count (through a permission-restricted local control socket), listener and storage configuration, and a credential-free user inventory. It does not start or stop the SFTP daemon; run it alongside an already-running server. The daemon creates `./data/admin.sock` by default with mode `0600`; set `ADMIN_SOCKET_PATH` on both processes to use another path. An existing socket path is never removed or replaced automatically. The local log viewer reads at most the latest 256 KiB and returns at most 200 lines (the TUI requests 100); it does not expose the entire rotating log history. Press `1` for the overview, `2` for users (`a` adds an account; press `m` in the form to switch between public-key and password authentication (password entry is masked and requires at least 12 characters); public-key accounts use a local OpenSSH public-key file; initial permissions are read + list; ↑/↓ selects an account; `d` requests enable/disable; `p` opens the permission editor, where `r`/`l`/`w`/`x` toggle read/list/write/delete; `y` saves and `n` cancels), `3` for active SSH connections (username, remote address and connection start time), `4` for the latest 100 log lines (`f` cycles all/error/warn/info filters), `r` to refresh, or `q` to exit.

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

Permission letters are `r`ead, `l`ist, `w`rite and delete (`x`); `none` revokes all four. Creation defaults to read+list. Passwords are accepted only through standard input, never as command-line arguments or environment-derived CLI flags. Public keys are read from a bounded file. Account changes prompt on a terminal; automation must explicitly pass `--yes`.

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

Storage diagnostics are exposed through `v-sftp storage status`, `v-sftp storage inspect`, `doctor`, and the MCP read-only tools `storage_status` / `storage_inspect`. Storage diagnostics report the unified Couchbase Lite database and account count. They do not expose file contents or perform staging cleanup.

The default listener is 0.0.0.0:2022. Choose an address appropriate to your network and firewall configuration.

### 3. Filesystem persistence

The SFTP service uses CompactFS by default. Each account receives an isolated CompactFS volume under `FILESYSTEM_STORAGE_DIR` (default `./data/filesystems`), containing a bbolt metadata database, immutable local chunk objects and a recoverable raw-writeback cache. The daemon keeps one engine open per active account and shares it across that account's concurrent SFTP sessions. `STORAGE_DB_DIR` and `STORAGE_DB_NAME` now identify the Couchbase Lite account database; they no longer select the SFTP filesystem backend.

Couchbase Lite remains required for account/authentication records and for the explicitly named legacy `mount-couchbase-fuse` command. The FUSE mount has not yet been ported to CompactFS and must not be mistaken for the SFTP data path. Backups must include both the account database and the complete CompactFS directory tree.

## Container and Kubernetes deployment

A non-root OCI image and Kustomize deployment are provided. The supported initial profile is a single replica with one persistent volume containing the Couchbase Lite account database, CompactFS account volumes, and SSH host key. Horizontal scaling remains disabled pending multi-process storage and host-key acceptance. See the [Kubernetes deployment guide](deploy/kubernetes/README.md).

## User accounts and permissions

User records are stored as Couchbase Lite account documents. Account IDs, username indexes and the sequence counter are committed transactionally. Filesystem metadata and payload chunks are stored separately by CompactFS. Password hashes remain bcrypt hashes; public keys are stored in OpenSSH authorized-key form.

The main fields include username, display and group names, bcrypt password hash, optional OpenSSH public key, permissions, and disabled status. Filesystem roots are virtual and keyed by account ID in Couchbase Lite; no host root path is stored in the account record.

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

### Migrating existing SQL accounts

Before upgrading an installation that still has the legacy SQLite or PostgreSQL account database, stop the v-sftp daemon and run the one-time importer against the existing database:

```sh
# SQLite
v-sftp-migrate-accounts --source-type sqlite --source-dsn ./data/sftp.db --storage-dir ./data/storage --storage-name v-sftp

# PostgreSQL
export LEGACY_DB_DSN="$LEGACY_POSTGRES_DSN"
v-sftp-migrate-accounts --source-type postgres --storage-dir ./data/storage --storage-name v-sftp
```

The importer preserves account IDs, usernames, display/group names, bcrypt hashes, public keys, permissions, disabled flags and creation timestamps. Re-running an identical import is safe; conflicting IDs or usernames fail closed. Verify the imported inventory with `v-sftp users list` before starting the upgraded daemon. Retain a cold backup of the legacy database until authentication and account inventory have been verified.

### Migrating existing Couchbase Lite filesystem data

Existing installations may still contain user files in the legacy Couchbase Lite filesystem. Stop the daemon and every FUSE mount, take a cold backup of the complete data directory, then run the one-time importer:

```sh
sudo systemctl stop v-sftp.service
sudo /usr/bin/v-sftp-migrate-filesystem \
  --source-db-dir /var/lib/v-sftp/storage \
  --source-db-name v-sftp \
  --destination-dir /var/lib/v-sftp/filesystems
sudo systemctl start v-sftp.service
```

The importer walks every account root, copies directories and file contents, preserves file modes and timestamps, and verifies each newly copied file with SHA-256 read-back. It is restartable: identical existing destination files are skipped; conflicting files are never overwritten. Keep the original cold backup until representative SFTP reads and writes have been verified. Do not treat a successful process exit as a substitute for checking the migrated account inventory and sample content. The daemon itself no longer reads `DB_TYPE` or `DB_DSN`.

## Configuration reference

| Variable | Default | Purpose |
|---|---|---|
| LISTEN_ADDR | 0.0.0.0:2022 | SSH/SFTP listen address |
| HOST_KEY_PATH | ./data/host_key | SSH host private-key path |
| STORAGE_DB_DIR | ./data/storage | Couchbase Lite account database directory |
| STORAGE_DB_NAME | v-sftp | Couchbase Lite account database name |
| FILESYSTEM_STORAGE_DIR | ./data/filesystems | CompactFS account-volume root |
| LOG_PATH | ./logs/sftp.log | Rotating log file |
| LOG_LEVEL | info | info or debug |
| ADMIN_SOCKET_PATH | ./data/admin.sock | Local administrative control socket (Unix domain socket) |

The server creates required account-database, CompactFS, and log directories as needed. If the configured host key does not exist, it generates one at the configured path on first run. Protect that key: changing it changes the server identity presented to SFTP clients.

## Linux FUSE database mount

On Linux, the legacy `mount-couchbase-fuse` command can expose one Couchbase Lite-backed user's virtual root. This remains a separate legacy path; normal SFTP sessions use CompactFS. The adapter supports directory traversal, metadata, chunk-backed range reads, file creation, staged writes, basic directory/file removal, and transactional file/directory rename.

Requirements:
- Linux with kernel FUSE support.
- `/dev/fuse` accessible to the mounting user.
- The user running the mount must have permission to access the configured database.
- The selected v-sftp account must have read and list permissions. Write, delete, and directory mutation operations additionally require their corresponding v-sftp permissions.
- The adapter enforces owner read/write/execute mode bits during lookup, open, and directory mutation. It does not use kernel `default_permissions`; mounted files are presented as owned by the mount process, because per-file UID/GID ownership is not modelled.

Build and mount:

```sh
go build -o v-sftp .
mkdir -p /mnt/v-sftp/alice
./v-sftp mount-couchbase-fuse alice /mnt/v-sftp/alice
```

The command loads the same `.env`, `STORAGE_DB_DIR`, and `STORAGE_DB_NAME` configuration as the SFTP service. It mounts only the named account's virtual root. Writes use the database's bounded staging writer: flush/fsync persists staging data, while successful file-handle release atomically publishes the completed file. A failed publication is returned as a FUSE release error and does not expose a partially written replacement.

The current writable contract is deliberately explicit:
- New files can be created and written at arbitrary offsets.
- Existing files support non-truncating random-offset updates. Untouched chunks remain in place; modified chunks are staged and atomically overlaid on successful release.
- Existing files can also be replaced through an explicit truncate-on-open.
- `mkdir`, `rm`, `rmdir`, and same-filesystem file/directory rename use the account's write/delete permissions. Directory subtree moves update path metadata transactionally without copying payload chunks.
- `O_APPEND` writes append at the current end of the open handle under its writer lock. If another append handle publishes first, a stale handle fails with `EAGAIN` rather than overwriting the earlier append; callers may reopen and retry. This protects data but does not yet provide transparent cross-process append serialization. Read/write (`O_RDWR`) handles are supported when the account has both read and write permissions; reads observe that handle's staged writes before publication. `chmod` and file-size/time changes are supported through `setattr`; ownership changes are rejected because per-file UID/GID ownership is not represented in the database. Unsupported operations fail rather than silently weakening atomicity or data preservation.
- Files remain invisible as completed namespace entries until the writer is released successfully.

Unmount from another terminal:

```sh
fusermount3 -u /mnt/v-sftp/alice
```

The mount process remains in the foreground until the mount is unmounted or the process exits. Do not run the SFTP daemon and FUSE mount with different database files or connection settings if they are intended to expose the same data.

## Development

### Core checks

```sh
go mod download
go test -short ./...
go vet ./...
go build ./...
```

The core GitHub Actions workflow is intentionally lean: isolated unit tests, vet and compilation only. Couchbase Lite storage-contract tests and SFTP protocol/OpenSSH interoperability live in separate workflows. Dedicated automated acceptance mounts FUSE in the Linux kernel and exercises the database-backed lifecycle; the separate FUSE workflow is a required release evidence gate. See [the test strategy](docs/TESTING.md) for exact tiers and local commands.

### Storage benchmarks

Benchmarks run in a separate workflow so a performance experiment does not delay or block mandatory correctness and build checks.

Run the Go storage benchmark suite locally:

```sh
go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The benchmark workflow also builds and runs lwext4: a real ext4 filesystem implementation operating on a RAM-backed block device through sector callbacks. It is not tmpfs or an in-process map.

See **[BENCHMARKS.md](BENCHMARKS.md)** for methodology, caveats, reproducible commands, and measured results.

## Roadmap

The storage-adapter implementation now uses Couchbase Lite for accounts, authentication, filesystem metadata and blobs, with staged publication, stable reader lifetimes and shared SFTP/FUSE storage. The remaining work is performance evidence on the current head, production-hardware soak/capacity testing, and external deployment/restore rehearsals.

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

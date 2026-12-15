# v-sftp

> **Project website:** [v-sftp — Keep the protocol. Choose the storage.](https://zharia.github.io/v-sftp/)
>
> **Production status:** not yet approved for production. Track the release gates in the [production go-live checklist](docs/PRODUCTION_GO_LIVE.md). See [health and liveness probes](docs/HEALTH_CHECKS.md) for service monitoring, and [agent and CLI operations](docs/AGENT_OPERATIONS.md) for automation.
>
> Explore [capabilities, engineering progress and benefits](docs/FEATURES_AND_BENEFITS.md), [installation and distribution](docs/PACKAGING.md), [Kubernetes deployment](deploy/kubernetes/README.md), [database FUSE support](docs/DATABASE_FUSE.md), [health and liveness probes](docs/HEALTH_CHECKS.md), [agent and CLI operations](docs/AGENT_OPERATIONS.md), [read-only web portal](docs/WEB_PORTAL.md), [architecture](https://zharia.github.io/v-sftp/#architecture), [capabilities](https://zharia.github.io/v-sftp/#capabilities), [storage model](https://zharia.github.io/v-sftp/#storage), [operations guide](https://zharia.github.io/v-sftp/#operations), and [engineering roadmap](https://zharia.github.io/v-sftp/#roadmap).

<p align="center">
  <strong>A practical, self-hosted SFTP service — with a database at its heart.</strong>
</p>
<p align="center">Secure file transfer, isolated user spaces, and storage choices from familiar directories to a SQL-backed virtual filesystem.</p>
<p align="center">
  <a href="https://github.com/zharia/v-sftp/actions/workflows/ci.yml"><img alt="Core CI" src="https://github.com/zharia/v-sftp/actions/workflows/ci.yml/badge.svg?branch=main"></a>
  <a href="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml"><img alt="Storage benchmarks" src="https://github.com/zharia/v-sftp/actions/workflows/benchmarks.yml/badge.svg?branch=main"></a>
  <img alt="Go 1.27.2+" src="https://img.shields.io/badge/Go-1.27.2%2B-00ADD8?logo=go&logoColor=white">
  <img alt="MIT License" src="https://img.shields.io/badge/License-MIT-blue.svg">
</p>

---

## What is v-sftp?

**v-sftp is a lightweight, self-hosted SFTP server written in Go.** It gives teams and applications a straightforward way to exchange files over the established SSH File Transfer Protocol, while retaining control over identity, permissions, and data storage.

It supports password and SSH public-key authentication, isolated per-user virtual roots, and two storage modes:

- **Filesystem storage** for conventional directory-backed deployments.
- **Database storage** for a SQL-backed virtual filesystem using SQLite or PostgreSQL.

The database backend goes beyond placing entire files in BLOB columns. It stores payloads in independently addressable chunks, supports bounded range reads, and stages writes before atomically publishing completed files. File metadata and content can therefore live in a database you already operate.

v-sftp is deliberately focused: a dependable SFTP boundary and a sound storage foundation, without requiring a sprawling platform or proprietary storage service.

## Why it matters

File transfer is infrastructure, but infrastructure should not become a tax on every team that needs it. v-sftp aims to make controlled file exchange easier to deploy, understand, and operate.

- **Your infrastructure, your rules.** Self-host the service and retain control over the database, host keys, network exposure, and operational policies.
- **A familiar protocol.** Use the broad ecosystem of SFTP clients and automation already deployed in production.
- **Clear user boundaries.** Each account receives an isolated virtual root and an explicit permission set.
- **Storage flexibility.** Start with ordinary directories, or keep file metadata and content in SQLite or PostgreSQL.
- **Measured engineering.** Storage performance is benchmarked independently, with methodology and trade-offs documented.

## A small contribution to a better world

The world does not need another opaque file-transfer platform that turns a simple exchange of data into a dependency on somebody else's cloud.

Useful infrastructure is infrastructure people can inspect, host, repair, and improve. By making secure file exchange easier to self-host, and by supporting open database engines alongside ordinary filesystem storage, v-sftp can help organisations retain custody of their information, reduce unnecessary platform dependence, and make better use of systems they already understand.

That is a modest ambition, but a consequential one: **more control over data, fewer needless dependencies, and dependable tools operated close to the people and services that need them.**

## Capabilities

| Area | Current capability |
|---|---|
| Protocol | SSH / SFTP |
| Authentication | Password (bcrypt) and SSH public key |
| User isolation | Per-user virtual filesystem root |
| Permissions | Read, list, write, and delete permission bits |
| Filesystem storage | Host filesystem, rooted beneath the configured base directory |
| Database storage | SQLite and PostgreSQL |
| Database file layout | Chunked payloads, metadata-oriented operations, bounded range reads |
| Database writes | Bounded staging and atomic publication when the write handle closes |
| Operations | Environment-based configuration, rotating logs, liveness and readiness probes |
| Container / Kubernetes | Non-root OCI image, Kustomize deployment, persistent state, probes and graceful shutdown |
| Linux FUSE | Database-backed mount with staged writes, permissions and lease fencing |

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
                 Storage backend choice
                    /             \
             filesystem         database
                  |             /       \
             host paths      SQLite   PostgreSQL
                                |
                     chunked file payloads
                     bounded range reads
                     staged atomic writes
```

The selected storage backend applies to the server as a whole; users do not independently choose a backend. Changing the setting does not migrate existing files.

## Getting started

### Requirements

- Go **1.27.2** or later.
- An optional `.env` configuration file, or equivalent process environment variables.
- SQLite (default) or a reachable PostgreSQL instance.
- A host key path writable by the service.

### 1. Configure

Create a .env file in the working directory:

```dotenv
DB_TYPE=sqlite
DB_DSN=./data/sftp.db
LISTEN_ADDR=0.0.0.0:2022
HEALTH_ADDR=127.0.0.1:8081
WEB_ADDR=127.0.0.1:8082
WEB_COOKIE_SECURE=true
WEB_SIGNUP_ENABLED=false
HOST_KEY_PATH=./data/host_key
STORAGE_BACKEND=filesystem
BASE_FS_ROOT=./data/fs
LOG_PATH=./logs/sftp.log
LOG_LEVEL=info
```

The application loads .env when present; process environment variables can be used directly and take precedence over values loaded from the file.

### 2. Build and run

```sh
CGO_ENABLED=0 go build -o v-sftp .
./v-sftp serve
```

Or run directly from source:

```sh
go run . serve
```

The `serve` command starts the SFTP listener, health endpoints, local administration socket, and read-only web portal in the foreground. Press Ctrl+C to shut it down cleanly. Running `v-sftp` without a command displays CLI help; it does not start the daemon. The portal includes a searchable, sortable file table, on-demand metadata inspection, and an immersive image gallery with animated navigation, keyboard/touch controls, image dimensions, and a contextual metadata panel. Preview formats and access boundaries are documented in [the web portal guide](docs/WEB_PORTAL.md).

Launch the optional administrative terminal interface with:

```sh
go run . tui
```

The TUI reads service health and operational state through the configured health endpoint and daemon-owned local control socket. It displays liveness/readiness, listener and storage configuration, active SSH connections, recent logs, and a credential-free user inventory. It does not open the service database or start/stop the daemon. It does not start or stop the SFTP daemon; run it alongside an already-running server. The daemon creates `./data/admin.sock` by default with mode `0600`; set `ADMIN_SOCKET_PATH` on both processes to use another path. An existing socket path is never removed or replaced automatically. The local log viewer reads at most the latest 256 KiB and returns at most 200 lines (the TUI requests 100); it does not expose the entire rotating log history. Press `1` for the overview, `2` for users (`a` adds an account; press `m` in the form to switch between public-key and password authentication (password entry is masked and requires at least 12 characters); public-key accounts use a local OpenSSH public-key file; initial permissions are read + list; ↑/↓ selects an account; `d` requests enable/disable; `p` opens the permission editor, where `r`/`l`/`w`/`x` toggle read/list/write/delete; `y` saves and `n` cancels), `3` for active SSH connections (username, remote address and connection start time), `4` for the latest 100 log lines (`f` cycles all/error/warn/info filters), `r` to refresh, or `q` to exit.

### Local management protocol

The daemon owns account administration. The CLI and TUI communicate with it through the versioned, permission-restricted Unix socket; neither client independently updates SQL records. The protocol exposes credential-free user inventory and account mutations, uses Linux kernel peer credentials for mutation attribution, and emits daemon-side audit events. The CLI, TUI and MCP adapter share this authority rather than opening the database independently. See [the protocol specification](docs/ADMIN_CONTROL_PROTOCOL.md) for envelopes, operations, bounds, idempotency and compatibility, and the [agent operations guide](docs/AGENT_OPERATIONS.md) for command examples, JSON output, capabilities discovery and MCP setup.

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
read -rsp 'Initial password: ' password; printf '\n'; printf '%s' "$password" | v-sftp users create --username bob --display-name "Bob Example" --group staff --password-stdin --yes; unset password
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

Global `--json` (or `--output json`) may appear before or after the command. JSON mode emits a single versioned envelope on stdout with a request ID, success flag, data, and structured error. Exit code 0 means the command completed and reported a healthy result; 2 indicates invalid arguments, unavailable control endpoints, or an unhealthy service. `capabilities` advertises the supported command surface, including account-management operations, output formats, and schema version.

`config show` exposes only an allowlist of non-secret settings; database DSNs, credentials, host-key material, and environment contents are never printed. `doctor` checks address syntax and service/control-channel reachability without mutating the service. Connection and log queries use the permission-restricted Unix socket configured by `ADMIN_SOCKET_PATH`.

The CLI includes both diagnostics and account administration. Account mutations are routed through the daemon-owned, versioned management service; the CLI never updates SQL records directly. The MCP adapter exposes the same daemon authority to local agent hosts.

Storage diagnostics are exposed through `v-sftp storage status`, `v-sftp storage inspect`, `doctor`, and the MCP read-only tools `storage_status` / `storage_inspect`. Database-backed reports include virtual-file counts, logical payload bytes, staged chunk counts, writer-lease counts, expired leases, schema version, and SQLite integrity status. Filesystem-backed reports state whether the configured root is available; payload capacity is not guessed from host filesystem metadata. These operations do not clean up staging or expired leases.

The default listener is 0.0.0.0:2022. Choose an address appropriate to your network and firewall configuration.

### 3. Choose a storage backend

**Filesystem (default)**

```dotenv
STORAGE_BACKEND=filesystem
BASE_FS_ROOT=./data/fs
```

Each user's root is maintained beneath BASE_FS_ROOT.

**Database**

```dotenv
STORAGE_BACKEND=database
DB_TYPE=sqlite
DB_DSN=./data/sftp.db
```

For PostgreSQL:

```dotenv
STORAGE_BACKEND=database
DB_TYPE=postgres
DB_DSN=postgres://user:password@db-host:5432/sftp?sslmode=require
```

Database mode stores virtual directories, metadata, and file content in the configured SQL database. SQLite uses BLOB storage; PostgreSQL uses BYTEA. The host SSH key and application logs remain ordinary files. Each authenticated user receives a database-backed virtual root; BASE_FS_ROOT is not used.

Uploads are staged and become visible as completed files when the SFTP write handle closes successfully. Existing files are not automatically migrated when changing storage backends.

## Container and Kubernetes deployment

A non-root OCI image and Kustomize deployment are provided. The supported initial profile is a single replica with persistent storage for the SSH host key and SQLite database. PostgreSQL is supported through a separate overlay, but horizontal scaling remains disabled pending multi-process storage and host-key acceptance. See the [Kubernetes deployment guide](deploy/kubernetes/README.md).

## User accounts and permissions

User records are stored in sftp_users. The schema is bootstrapped from sqlite_ddl.sql for SQLite or postgres_ddl.sql for PostgreSQL.

The main fields include username, display and group names, bcrypt password hash, optional OpenSSH public key, root path, permissions, and disabled status.

| Value | Permission |
|---:|---|
| 1 | Read |
| 2 | List |
| 4 | Write |
| 8 | Delete |

Combine values to grant multiple permissions. For example, 7 grants read, list, and write.

Illustrative SQLite account:

```sql
INSERT INTO sftp_users
  (display_name, group_name, username, password_hash, public_key, root_path, perms, disabled)
VALUES
  ('Alice Doe', 'default', 'alice', '$2y$...bcrypt-hash...', NULL, '', 7, 0);
```

Use a real bcrypt hash and an appropriately provisioned account. Public keys should be supplied in the standard single-line OpenSSH authorized-key format. An empty filesystem root_path defaults to BASE_FS_ROOT/username.

## Configuration reference

| Variable | Default | Purpose |
|---|---|---|
| DB_TYPE | sqlite | SQL driver: sqlite or postgres |
| DB_DSN | ./data/sftp.db | Database path or connection string |
| LISTEN_ADDR | 0.0.0.0:2022 | SSH/SFTP listen address |
| HOST_KEY_PATH | ./data/host_key | SSH host private-key path |
| STORAGE_BACKEND | filesystem | filesystem or database |
| BASE_FS_ROOT | ./data/fs | Filesystem backend's user-root directory |
| LOG_PATH | ./logs/sftp.log | Rotating log file |
| LOG_LEVEL | info | info or debug |
| ADMIN_SOCKET_PATH | ./data/admin.sock | Local administrative control socket (Unix domain socket) |

The server creates required data and log directories as needed. If the configured host key does not exist, it generates one at the configured path on first run. Protect that key: changing it changes the server identity presented to SFTP clients.

## Linux FUSE database mount

On Linux, v-sftp can expose one database-backed user's virtual root as a local filesystem mount backed directly by SQLite or PostgreSQL. The adapter supports directory traversal, metadata, chunk-backed range reads, file creation, staged writes, basic directory/file removal, and transactional file/directory rename.

Requirements:
- Linux with kernel FUSE support.
- `/dev/fuse` accessible to the mounting user.
- The user running the mount must have permission to access the configured database.
- The selected v-sftp account must have read and list permissions. Write, delete, and directory mutation operations additionally require their corresponding v-sftp permissions.
- The adapter enforces owner read/write/execute mode bits during lookup, open, and directory mutation. It does not use kernel `default_permissions`; mounted files are presented as owned by the mount process, because per-file UID/GID ownership is not modelled.

Build and mount:

```sh
CGO_ENABLED=0 go build -o v-sftp .
mkdir -p /mnt/v-sftp/alice
./v-sftp mount-db-fuse alice /mnt/v-sftp/alice
```

The command loads the same `.env`, `DB_TYPE`, and `DB_DSN` configuration as the SFTP service. It mounts only the named account's virtual root. Writes use the database's bounded staging writer: flush/fsync persists staging data, while successful file-handle release atomically publishes the completed file. A failed publication is returned as a FUSE release error and does not expose a partially written replacement.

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
CGO_ENABLED=0 go test -short ./...
go vet ./...
CGO_ENABLED=0 go build ./...
```

The core GitHub Actions workflow is intentionally lean: isolated unit tests, vet and compilation only. PostgreSQL-backed tests, SFTP protocol/FUSE adapter integration, real OpenSSH interoperability, and mounted-kernel FUSE acceptance live in separate workflows. See [the test strategy](docs/TESTING.md) for exact tiers and local commands.

### Storage benchmarks

Benchmarks run in a separate workflow so a performance experiment does not delay or block mandatory correctness and build checks.

Run the Go storage benchmark suite locally:

```sh
CGO_ENABLED=0 go test -run '^$' -bench '^BenchmarkStorage' -benchmem -benchtime=3s -count=5
```

The benchmark workflow also builds and runs lwext4: a real ext4 filesystem implementation operating on a RAM-backed block device through sector callbacks. It is not tmpfs, an in-process map, or SQLite :memory:.

See **[BENCHMARKS.md](BENCHMARKS.md)** for methodology, caveats, reproducible commands, and measured results.

## Roadmap

The immediate objective is a robust storage foundation: cross-database parity, race-safe staging reclamation, concurrent access semantics, end-to-end SFTP coverage, failure recovery, and useful operational diagnostics.

Policy engines and external storage/data-plane adapters are deliberately deferred until those foundation exit criteria are met.

See **[ROADMAP.md](ROADMAP.md)** for current priorities and acceptance criteria.

## Security and operations

- Use public-key authentication where practical and protect private keys.
- Store bcrypt password hashes, never plaintext passwords.
- Protect the SSH host key and include it in your backup and recovery plan.
- Restrict network exposure with firewall rules and an appropriate listen address.
- Use PostgreSQL TLS verification appropriate to your deployment; do not disable certificate verification in production.
- Back up the database consistently. Database mode places user file content in that database.
- Review the roadmap before treating database-backed storage as production-ready for multi-instance deployments; lease/reclamation and broader concurrency verification remain active foundation work.

## Project structure

```text
.
├── main.go
├── handlers.go
├── store.go
├── database_fs.go
├── sqlite_ddl.sql
├── postgres_ddl.sql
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

## Run the latest release automatically

The `scripts/v-sftp-up` launcher checks GitHub Releases each time it is run. It downloads a newer standalone executable only when needed, verifies its SHA-256 checksum, caches versioned binaries beneath `~/.local/share/v-sftp`, and starts the daemon. It supports Linux and macOS on amd64 and arm64.

Install the launcher once:

```sh
mkdir -p ~/.local/bin
cp scripts/v-sftp-up ~/.local/bin/v-sftp-up
chmod 0755 ~/.local/bin/v-sftp-up
```

Then start (or update and start) the service with:

```sh
v-sftp-up
```

The launcher invokes `v-sftp serve`. Additional arguments are passed to the service command. Ensure `~/.local/bin` is on your `PATH`. It requires Bash, curl, jq, and a SHA-256 utility (`sha256sum` or `shasum`). Existing configuration and persistent data remain outside the release cache.

## Download a compiled release

Ready-to-run, **standalone executables** are published on the [GitHub Releases page](https://github.com/zharia/v-sftp/releases/latest). Each platform asset is the application binary itself—not an archive or installer. The Go runtime, SQLite driver, administrative TUI, MCP adapter, and web portal assets are compiled or embedded into that executable. No Go installation or separate application files are required.

For Linux x86-64, download `v-sftp_<version>_linux_amd64`, then run:

```sh
chmod +x v-sftp_*_linux_amd64
./v-sftp_*_linux_amd64
```

The executable creates its data directories and SSH host key on first start. Configure it through environment variables or an optional `.env` file. Linux database FUSE mounting still requires the host's kernel FUSE support and access to `/dev/fuse`; PostgreSQL mode requires a reachable PostgreSQL server. See [the release and installation guide](docs/PACKAGING.md) for platform selection and checksums.

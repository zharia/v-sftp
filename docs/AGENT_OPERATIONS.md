# CLI and agent operations

This guide documents the administration surface present on `workstream/storage-adapter`: the daemon-owned CLI, TUI and stdio MCP adapter. They communicate with the running daemon over its local Unix socket; they do not open the account database independently. Release availability remains governed by the packaging and production go-live checklists.

## Architecture

The daemon is the sole authority for management operations:

```text
Human operator ── v-sftp TUI ─────────┐
Automation ───── v-sftp CLI ─────────┼── Unix socket ── daemon management service ── UserStore
MCP host ──────── v-sftp mcp serve ──┘
```

The CLI, TUI and MCP adapter do not open or mutate the service database independently. This keeps authorization, validation, audit events and state changes at the daemon boundary.

## Discover the interface

Start with machine-readable capability discovery:

```sh
v-sftp --json capabilities
v-sftp --json version
v-sftp --json status
v-sftp doctor
```

JSON responses use a versioned envelope with a request ID, success flag, data and structured error. Human-readable diagnostics go to standard error; JSON output remains clean on standard output. Consumers should branch on stable error codes rather than parse human-readable messages.

The capabilities response advertises supported commands, output formats, the management transport, schema version, mutation-confirmation requirements and password-input constraints. Treat it as the runtime contract: do not assume a command exists merely because a newer documentation page describes it.

## CLI commands

### Service and diagnostics

```sh
v-sftp version
v-sftp capabilities
v-sftp status
v-sftp doctor
v-sftp config show
v-sftp service health
v-sftp service readiness
v-sftp connections list
v-sftp connections count
v-sftp logs tail --lines 50
```

Configuration output is allowlisted and excludes database DSNs and credentials. Logs are bounded; the CLI does not dump the complete rotating log history.

### Storage inspection

```sh
v-sftp storage status
v-sftp storage inspect
v-sftp --json storage inspect
```

The report identifies the CompactFS filesystem backend and Couchbase Lite account-store connectivity, account count and the fact that filesystem volumes are opened on demand. It does not yet perform a deep integrity scan of every CompactFS account volume. Account documents and username indexes reside in Couchbase Lite; filesystem namespace metadata and file content reside in CompactFS. Inspection is read-only: it does not expose credentials or file contents, reclaim expired writer stages, delete files or repair storage.

### Account administration

```sh
v-sftp users list
v-sftp users get 42
v-sftp users disable 42
v-sftp users enable 42
v-sftp users permissions 42 --permissions r,l
v-sftp users create --username alice --display-name "Alice Example" --group staff --public-key-file ./alice.pub
```

Mutations prompt for confirmation when attached to a terminal. Automation must supply `--yes`. Permission letters are:

| Letter | Permission | Bit |
|---|---|---:|
| `r` | Read | 1 |
| `l` | List | 2 |
| `w` | Write | 4 |
| `x` | Delete | 8 |

Permission updates replace the complete permission set; they do not add to the existing set. Use `none` to revoke all four permissions.

Password creation reads from standard input, never a command-line password flag:

```sh
read -rsp 'Initial password: ' password
printf '\\n'
printf '%s' "$password" | v-sftp users create \
  --username bob --display-name "Bob Example" --group staff \
  --password-stdin --yes
unset password
```

The password policy is 12–72 bytes. Prefer public-key authentication where practical. Public-key input is bounded and validated as one OpenSSH public key.

### Idempotent mutations

Supply a stable request ID when a client may need to retry after a timeout:

```sh
v-sftp --json --request-id provision-user-2026-0042 users create \
  --username alice --display-name "Alice Example" --group staff \
  --public-key-file ./alice.pub --yes
```

The daemon binds a request ID to the peer UID and request fingerprint. Repeating the same mutation with the same request ID during the same daemon lifetime replays the original successful response. Reusing that ID with different request content returns `REQUEST_ID_CONFLICT`.

The idempotency cache is in memory and is not durable across daemon restarts. Do not treat it as a persistent exactly-once guarantee.

## Interactive TUI

Launch the TUI with:

```sh
v-sftp tui
```

It connects to the running daemon through the management socket. It does not start or stop the SFTP service or create a second database authority.

| Key | Function |
|---|---|
| `1` | Overview and service health |
| `2` | User administration |
| `3` | Active SSH connections |
| `4` | Recent logs |
| `↑` / `↓` | Select a user |
| `a` | Add an account |
| `d` | Stage enable/disable |
| `p` | Open the permission editor |
| `r`, `l`, `w`, `x` | Toggle read/list/write/delete in the editor |
| `y` | Confirm or save |
| `n` / `Esc` | Cancel |
| `f` | Cycle log filters |
| `r` | Refresh |
| `q` | Quit |

Permission changes are staged until saved. The user inventory omits password hashes, public keys and filesystem paths. Disabling an account blocks future authentication but does not disconnect existing SSH transports.

## MCP server

Run the adapter as a local stdio child process:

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

The daemon must already be running, and the MCP process must have access to its administrative socket.

Available tools:

| Tool | Effect | Mutation? |
|---|---|---|
| `users_list` | List credential-free account summaries | No |
| `users_get` | Retrieve one account by ID | No |
| `storage_status` | Return storage health and backend information | No |
| `storage_inspect` | Return supported usage and integrity metrics | No |
| `users_set_enabled` | Enable or disable an account | Yes |
| `users_set_permissions` | Replace the permission bitset | Yes |
| `users_create_public_key` | Create a public-key account | Yes |
| `users_create_password` | Create a password account | Yes |

Every MCP mutation requires `confirm: true`. Mutation tools accept an optional `request_id` for retry-safe operation.

**MCP password warning:** password creation transmits the password in MCP tool arguments. The MCP host may retain arguments in logs, traces or conversation transcripts. Use only a trusted local host that protects this data; prefer public-key creation. The confirmation flag is an intent guard, not an authorization boundary.

## Security model and operational boundaries

- The management socket is local-only and mode `0600`. Its canonical parent directory is created with mode `0700` when absent and must not be group/world-writable when it already exists. Active sockets and non-socket paths are never replaced; confirmed stale sockets are reclaimed only after inode identity is rechecked.
- Linux mutation attribution uses `SO_PEERCRED`; callers cannot nominate their own audit actor.
- Platforms without supported peer credentials fail closed for mutations.
- Request and response sizes and processing deadlines are bounded.
- Credentials are excluded from management responses and audit records.
- The MCP adapter inherits the operating-system identity and socket permissions of its parent. It does not add remote authentication or privilege elevation.
- Account disablement does not terminate already-established SSH transports. Permission changes likewise affect new sessions only; existing sessions retain the permission snapshot established at authentication and must be disconnected or the daemon restarted for immediate revocation.
- Storage inspection is non-destructive and does not perform remediation.

See [the management protocol specification](ADMIN_CONTROL_PROTOCOL.md) for the wire contract and [the production go-live checklist](PRODUCTION_GO_LIVE.md) for release acceptance gates.


## Account revocation semantics

Account disablement and permission updates are persisted immediately in Couchbase Lite and apply to subsequent authentication/session setup. Existing SFTP sessions retain the account and permission snapshot established for that session; they are not asynchronously revoked. If access must be revoked immediately, terminate the affected transport through the host's operational controls or restart the daemon to close all active transports. Do not treat account disablement alone as a mechanism for interrupting an already-running transfer.

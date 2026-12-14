# Test strategy

The repository uses deliberately separate verification tiers. The default developer loop is the fast unit gate; service-backed integration, real client interoperability, kernel mounts, packaging and benchmarks are independent jobs.

## Test tiers

| Tier | Invocation | Coverage | When it runs |
| --- | --- | --- | --- |
| Unit / core | `go test -short ./...`, `go vet ./...`, `go build ./...` | Isolated tests, SQLite in-memory storage contracts, authentication, host-key handling, filesystem confinement, health endpoints and compilation | Every push to `main`, `development` and the SQLite workstream |
| Integration | `go test -tags=integration -count=1 ./...` with PostgreSQL | SFTP protocol over an in-process transport, FUSE node/operation contracts, PostgreSQL multi-connection and lease/reaper behaviour | Push to `main`, weekly schedule, manual dispatch |
| End-to-end | OpenSSH client and an actual kernel FUSE mount | Real OpenSSH SFTP command-line interoperability and mounted filesystem behaviour through Linux VFS | Release tags, weekly schedule, manual dispatch |
| Race / concurrency | Go race detector across unit, SFTP, FUSE and PostgreSQL groups | Data races and concurrent access defects | Weekly schedule or manual dispatch |
| Benchmarks | Dedicated Go storage and RAM-backed ext4 jobs | Performance measurements; never a correctness gate for ordinary changes | Weekly schedule or manual dispatch |
| Packaging / Nix | Existing package and Nix workflows | Distribution artifacts, manual pages, flake evaluation and package builds | Mainline packaging changes or manual dispatch |

## Build tags

- Tests in `sftp_integration_test.go` and `fuse_linux_test.go` carry the `integration` build tag.
- `openssh_interop_test.go` carries the `e2e` build tag.
- The integration workflow splits work into independent PostgreSQL storage/lease, SFTP protocol/disconnect, and FUSE operation jobs. PostgreSQL tests are enabled through `POSTGRES_TEST_DSN`; the protocol and FUSE tests use the `integration` tag.
- The mounted FUSE test may skip when the kernel device is unavailable in a general integration environment. The dedicated E2E job sets `REQUIRE_FUSE_MOUNT=1`; missing `/dev/fuse` or a failed mount is therefore a hard failure, never a green skip.

## Developer commands

Fast local feedback:

```sh
go test -short ./...
go vet ./...
go build ./...
```

Extended database and protocol verification:

```sh
POSTGRES_TEST_DSN='postgres://postgres:postgres@localhost:5432/v_sftp_test?sslmode=disable' \
  go test -tags=integration -count=1 ./...
```

OpenSSH acceptance:

```sh
go test -tags=e2e -run '^TestOpenSSHClientSFTPInterop$' -count=1 -v .
```

Mounted FUSE acceptance (Linux with a usable `/dev/fuse`):

```sh
REQUIRE_FUSE_MOUNT=1 go test -tags=integration -run '^TestDatabaseFuseMountEndToEnd$' -count=1 -v .
```

Race detection is deliberately separate from the fast gate. It has independent unit, protocol, FUSE and PostgreSQL jobs so a concurrency regression is attributed to the relevant subsystem.

## Gate interpretation

A green core workflow means the code is quick-testable, statically checked and buildable. It does not imply PostgreSQL, OpenSSH, mounted FUSE, package or performance acceptance.

A green integration workflow provides service-backed database and in-process protocol/adapter evidence. A green E2E workflow provides real-client and kernel-mount evidence. The database FUSE adapter is implemented; the mounted FUSE E2E tier verifies its interaction with the actual Linux kernel and host environment, rather than serving as the implementation milestone. Production approval still requires the remaining operational, recovery, backup/restore and deployment checks in [the production go-live checklist](PRODUCTION_GO_LIVE.md).

Do not place benchmarks, release packaging, or host-dependent mounted FUSE tests in the default unit gate. Keep each tier independently runnable so failures identify the relevant class of defect.

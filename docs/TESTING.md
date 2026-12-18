# Test strategy

Verification is divided into unit and storage-contract checks, SFTP protocol integration, real-client acceptance, kernel-mounted FUSE acceptance, deployment/restore acceptance, race detection and packaging. Couchbase Lite C 4.1.3 stores account and authentication records. CompactFS stores filesystem metadata and file content; the SFTP and Linux FUSE adapters share the same per-account CompactFS volumes.

## Test tiers

| Tier | Invocation / workflow | Coverage | When it runs |
| --- | --- | --- | --- |
| Core | `go test -short ./...`, `go vet ./...`, `go build ./...` | Unit tests, account/authentication, storage adapters, CLI and compilation | Core CI |
| CompactFS contract | `go test -count=1 ./internal/storage/compactfs` | Namespace, staged writes, immutable publication, sparse files, reader snapshots, directory cache, manager lifecycle and recovery | Core CI and dedicated storage jobs |
| Optional import utilities | `go test -count=1 ./cmd/migrate-filesystem` | Legacy-data import utility regression coverage; not a production deployment or release gate | Core CI |
| SFTP integration | Integration workflow | Protocol operations, concurrent sessions, reconnect, CompactFS behaviour and real-daemon SIGTERM/SIGINT shutdown during an active upload | Push / scheduled / manual, as configured |
| Dependency security | Security and dependency audit workflow | Reachable Go vulnerability scan and Go dependency licence inventory | Go module/workflow changes and scheduled |
| OpenSSH end-to-end | OpenSSH E2E workflow | Real-client interoperability against the production CompactFS data path | Dedicated acceptance workflow |
| Kernel FUSE | Kernel-mounted FUSE acceptance workflow | Actual Linux VFS create/write/read, random-offset updates, fsync, truncate, rename, unlink, open-handle lifetime and remount persistence | Dedicated acceptance workflow |
| Container / Kubernetes | Container and Kubernetes acceptance workflows | Persistent state across restart, manifests, live PVC backup and restore | Dedicated acceptance workflows |
| Race / concurrency | Go race detector workflows | Data races and concurrent access defects | Scheduled / manual |
| Benchmarks | Storage and SFTP throughput workflows | Storage microbenchmarks and paired V-SFTP CompactFS/OpenSSH transfers | Scheduled / manual |
| Packaging | Package / release workflows | GoReleaser, man pages, native library linking, runtime availability and distribution artifacts | Packaging changes / manual |

Storage-root tests use dedicated private `0700` directories. `testing.T.TempDir()` itself is not assumed to satisfy the production storage permission contract.

## Native dependency

Couchbase Lite C 4.1.3 is installed by `.github/actions/setup-couchbase-lite`. Builds require Linux CGo, a C compiler, Couchbase Lite headers and the native `libcblite` runtime. CI provisions these; developers should not need to compile Couchbase Lite themselves. The native Community binary is outside the Go vulnerability/licence scan; its distribution restrictions and required external clearance are recorded in `DEPENDENCY_SECURITY_REVIEW.md`.

## Storage boundaries

- Couchbase Lite is the account/authentication store and the source for one-time migration of legacy filesystem data.
- CompactFS is the filesystem engine for both SFTP and Linux FUSE. Each account has an isolated volume under `FILESYSTEM_STORAGE_DIR`.
- The daemon keeps one CompactFS engine open per account and shares it across sessions. Multiple independent server processes or replicas sharing an account volume are not an accepted deployment profile.
- Optional legacy-data import utilities remain outside the supported production path. Fresh production deployments create new accounts and empty CompactFS volumes; seeded development data is disposable and no migration is a release gate.
- The general integration environment may not have `/dev/fuse`; the dedicated kernel-mounted workflow provisions and verifies it, and treats a missing device or failed mount as a hard failure.
- SQLite and PostgreSQL are migration sources only; they are not runtime account or filesystem backends.

## Developer commands

Fast local feedback:

```sh
go test -short ./...
go vet ./...
go build ./...
```

Focused CompactFS and migration checks:

```sh
go test -count=1 ./internal/storage/compactfs
go test -count=1 ./cmd/migrate-filesystem
```

SFTP protocol integration:

```sh
go test -tags=integration -count=1 ./...
```

The kernel-mounted acceptance workflow uses the dedicated `fuseacceptance` build tag and requires a usable `/dev/fuse` device.

## Gate interpretation

A green core workflow means the code is unit-testable, statically checked and buildable. It does not imply OpenSSH, kernel-mounted FUSE, package, backup/restore or performance acceptance.

A green OpenSSH workflow provides real-client evidence for the CompactFS-backed SFTP path. The SFTP integration workflow also launches the real daemon, signals it during an active replacement upload, verifies the committed file survives forced transport closure, then restarts the daemon and verifies SIGINT shutdown. The separate kernel-mounted FUSE workflow provides actual VFS lifecycle evidence. Container and Kubernetes workflows provide deployment and persistence evidence. Production approval still requires the operational, recovery, backup/restore and deployment checks in [the production go-live checklist](PRODUCTION_GO_LIVE.md).

Do not place benchmarks, release packaging or host-dependent mounted FUSE tests in the default unit gate.

# Test strategy

Verification is split into fast code-quality checks and dedicated acceptance layers. The production data path uses Couchbase Lite C 4.1.3 for account/authentication records and CompactFS for per-account filesystem metadata and content.

## Test tiers

| Tier | Invocation / workflow | Coverage |
|---|---|---|
| Core | `go test -short ./...`, `go vet ./...`, `go build ./...` | Unit tests, account/authentication, adapters, CLI and compilation |
| CompactFS contract | `go test -count=1 ./internal/storage/compactfs` | Namespace, staged writes, immutable publication, sparse files, reader snapshots, directory metadata, manager lifecycle and recovery |
| SFTP integration | Integration workflow | Protocol operations, concurrent sessions, reconnect, disconnect, daemon shutdown and backup/restore |
| OpenSSH E2E | OpenSSH workflow | Real-client interoperability against CompactFS-backed SFTP |
| Kernel FUSE | Dedicated `fuseacceptance` workflow | Actual Linux VFS create/write, fsync-before-release visibility, release publication, random writes, inode lifetime, rename/unlink and remount persistence |
| Security/dependencies | Security workflow | Reachable Go vulnerability scan and Go dependency licence inventory |
| Container | Container acceptance | Non-root runtime, persistent restart, SBOM, provenance, deterministic application payload and image scan |
| Kubernetes | Schema and live-acceptance workflows | Manifest validation, disposable-kind deployment, persistent PVC cold backup/restore |
| Packaging | Package workflow | Debian lifecycle, native linking, manual pages, systemd configuration and persistence |
| Benchmarks | Storage and SFTP throughput workflows | Storage microbenchmarks, resource envelope and paired SFTP/OpenSSH workloads |

The canonical final-batch run IDs and outcomes are maintained in [the current status register](workstreams/storage-adapter-status.md). A passing benchmark workflow means the harness completed; it does not establish a performance win.

## Native dependency

Couchbase Lite C 4.1.3 is installed by `.github/actions/setup-couchbase-lite`. Source builds require Linux CGo, a C compiler, headers and the native runtime. The native Community binary is outside the Go vulnerability/licence scan; its distribution restrictions are a separate legal gate documented in [DEPENDENCY_SECURITY_REVIEW.md](DEPENDENCY_SECURITY_REVIEW.md).

## Storage and ownership boundaries

- Couchbase Lite stores account/authentication records only.
- CompactFS is the filesystem engine for SFTP and Linux FUSE.
- Each account has an isolated volume under `FILESYSTEM_STORAGE_DIR`.
- One process owns the account database and CompactFS volumes at a time. SFTP daemon, standalone FUSE, backup and restore must hand off ownership.
- Fresh production provisioning uses empty account and filesystem stores. Optional legacy import utilities are not a production prerequisite.
- SQLite and PostgreSQL are not runtime backends.
- The general integration runner may not have `/dev/fuse`; the dedicated kernel-mounted workflow provisions it and treats a missing device or failed mount as a hard failure.

## Developer commands

```sh
go test -short ./...
go vet ./...
go build ./...
go test -count=1 ./internal/storage/compactfs
go test -tags=integration -count=1 ./...
```

The mounted FUSE workflow requires Linux, `/dev/fuse`, `fusermount3` and the dedicated `fuseacceptance` build tag.

## Gate interpretation

A green core workflow means code is unit-testable, statically checked and buildable. It does not imply OpenSSH, mounted FUSE, package, backup/restore, Kubernetes or performance acceptance. Each dedicated workflow proves only its stated scope.

Repository-hosted acceptance does not replace target-environment approval. Production CSI, network policy, secrets, backup custody/retention/RPO/RTO, target hardware soak and independent security review remain external release gates. See [PRODUCTION_GO_LIVE.md](PRODUCTION_GO_LIVE.md).

# Test strategy

Verification is divided into fast unit checks, storage-contract tests, SFTP/FUSE integration, real-client acceptance, race detection and packaging. Filesystem metadata, payload blobs and account/authentication records are all persisted in Couchbase Lite C. The one-time legacy importer is tested against SQLite fixtures; no SQL runtime backend remains.

## Test tiers

| Tier | Invocation | Coverage | When it runs |
| --- | --- | --- | --- |
| Core | `go test -short ./...`, `go vet ./...`, `go build ./...` | Authentication and account-document tests, Couchbase Lite storage tests, legacy SQL-import fixtures, admin/control protocol, health checks and compilation | Every push to active development branches |
| Storage contract | `go test -count=1 ./internal/storage/couchbase` | Documents/blobs, staged writers, chunk reuse, sparse files, truncation, reader snapshots, rename, unlink and recovery | Core CI and manual dispatch |
| Integration | `go test -tags=integration -count=1 ./...` | SFTP protocol over an in-process transport and storage contract; dedicated end-to-end workflow exercises OpenSSH interoperability | Mainline, weekly schedule, manual dispatch |
| End-to-end | OpenSSH client | Real OpenSSH SFTP interoperability | Release tags, weekly schedule, manual dispatch |
| Race / concurrency | Go race detector across storage, SFTP and FUSE groups | Data races and concurrent access defects | Weekly schedule or manual dispatch |
| Benchmarks | Dedicated Go storage and RAM-backed ext4 jobs | Performance measurements; not a correctness gate | Weekly schedule or manual dispatch |
| Packaging | GoReleaser, manual pages, container and Nix checks | Native library linking, runtime availability, distribution artifacts and deployment packaging | Packaging changes or manual dispatch |

## Native dependency

Couchbase Lite C 4.1.3 is installed by `.github/actions/setup-couchbase-lite`. Tests and builds require Linux CGo, the C compiler, Couchbase Lite headers and the native `libcblite` runtime. CI provisions these; developers should not need to compile Couchbase Lite themselves.

## Integration behaviour

- SFTP and FUSE use the Couchbase Lite storage contract; neither adapter talks directly to Couchbase APIs.
- The daemon has no SQL runtime dependency. SQLite and PostgreSQL drivers are isolated to the one-time legacy account importer.
- Do not reintroduce SQL-backed account persistence or PostgreSQL runtime configuration.
- The mounted FUSE test may skip when `/dev/fuse` is unavailable in a general integration environment. The dedicated kernel-mounted FUSE acceptance workflow provisions `/dev/fuse`, sets `REQUIRE_FUSE_MOUNT=1`, and treats a missing device or failed mount as a hard failure.
- Multiple server processes or replicas are not an accepted deployment profile until cross-process writer-lease and recovery behaviour is proven.

## Developer commands

Fast local feedback:

```sh
go test -short ./...
go vet ./...
go build ./...
```

Focused storage contract:

```sh
go test -count=1 ./internal/storage/couchbase
```

SFTP protocol acceptance:

```sh
go test -tags=integration -run '^TestSFTP' -count=1 -v .
```

Mounted FUSE acceptance (Linux with a usable `/dev/fuse`):

```sh
REQUIRE_FUSE_MOUNT=1 go test -tags=integration -run '^TestDatabaseFuseMountEndToEnd$' -count=1 -v .
```

Race detection is separate from the fast gate. Keep storage, protocol and FUSE jobs independently runnable so failures identify the relevant subsystem.

## Gate interpretation

A green core workflow means code is quick-testable, statically checked and buildable. It does not imply OpenSSH, mounted FUSE, package, backup/restore or performance acceptance.

A green integration workflow provides Couchbase Lite storage and in-process protocol/adapter evidence. A green E2E workflow provides real-client evidence. The separate kernel-mounted FUSE workflow provides mounted lifecycle evidence. Production approval still requires the operational, recovery, backup/restore and deployment checks in [the production go-live checklist](PRODUCTION_GO_LIVE.md).

Do not place benchmarks, release packaging or host-dependent mounted FUSE tests in the default unit gate.

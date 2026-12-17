# Couchbase Lite FUSE filesystem

The Linux FUSE adapter exposes one v-sftp account's Couchbase Lite-backed virtual root as a local mount. It uses the same Couchbase Lite documents, blob store, staged writer, optimistic revision checks, and lease recovery as the SFTP server.

## Build and requirements

- Linux with kernel FUSE support and an accessible `/dev/fuse`.
- The `fusermount3` helper (normally supplied by `fuse3`).
- The Couchbase Lite C runtime and an existing, enabled account. Account records share the same Couchbase Lite database as filesystem metadata and blobs.
- The account must have both read and list permissions to mount. Write and delete operations are separately gated by account permissions.

The adapter is Linux-only. Other operating systems return an explicit unsupported-platform error.

## Mount

The command runs in the foreground:

```sh
mkdir -p /mnt/v-sftp/alice
v-sftp mount-couchbase-fuse alice /mnt/v-sftp/alice
```

It reads `STORAGE_DB_DIR` and `STORAGE_DB_NAME` from the same environment and optional `.env` file as the server. The mountpoint is made absolute, created if absent, and must be an empty directory. The adapter does not enable `allow_other`; access is limited to the mounting user by default. Kernel `default_permissions` checking is enabled in addition to v-sftp account and stored mode checks.

Unmount with:

```sh
fusermount3 -u /mnt/v-sftp/alice
```

SIGINT, SIGTERM, and SIGHUP trigger an orderly unmount. Stop the mount before stopping its database service.

## Supported operations

| Operation | Behaviour |
|---|---|
| Lookup / stat / getattr | Metadata-only database queries |
| Readdir | Indexed direct-child listing |
| Read | Range reads from chunk storage |
| Create / write | Staged writes; publication on successful release |
| Read/write open | Reads see the handle's own staged writes |
| Append | Serialized per handle; stale concurrent append handles fail rather than merge |
| Flush / fsync | Persist staged chunks without publishing |
| Release | Atomically publish complete content and metadata |
| Truncate | Zero, shrink, and extend; shrinking removes stale chunks and extension reads as zero-filled |
| Chmod / timestamps | Supported through setattr |
| Mkdir / unlink / rmdir | Permission checked; rmdir refuses non-empty directories |
| Rename | Atomic file and subtree moves; file replacement and empty-directory replacement supported |
| O_EXCL create | Database lease reservation prevents concurrent exclusive creates across processes |

The database writer uses bounded in-memory chunk buffering. Staging and publication are governed by the same lease and revision fencing as SFTP writes. An open writer follows a file or directory rename. A stale concurrent writer fails at publication rather than silently creating mixed content.

## Permission and metadata model

- Account-level read, list, write, and delete permissions are enforced by the adapter.
- Stored owner permission bits are checked by the adapter. The kernel also applies the mounted file's mode bits through `default_permissions`.
- Files and directories are presented with the mounting daemon's UID and GID. Database records do not currently represent POSIX ownership.
- chown/chgrp requests are rejected with EPERM. A chmod request that the kernel bundles with unchanged ownership fields is allowed.
- Symlinks, hard links, device nodes, sockets, FIFOs, xattrs, ACLs, and rename-exchange are not represented by the Couchbase Lite filesystem and are unsupported.
- Rename replacement is atomic. Replacing a non-empty directory is rejected. Cross-account and cross-filesystem moves are not supported.

## Consistency and failure behaviour

- FUSE writes are not visible as a completed file until the handle is released successfully.
- `flush` and `fsync` make staged chunks durable but do not publish the final namespace entry.
- A process crash or forced unmount may leave staged data. The Couchbase Lite lease recovery removes abandoned staging after lease expiry; the previous published file remains intact.
- A stale writer, expired lease, or conflicting concurrent update returns an error. Applications must handle failed close/release and retry the complete operation when appropriate.
- A failed publication is not reported as success. The adapter does not promise that an application which ignores writeback errors has durable data.
- SFTP and FUSE can access the same database. Concurrent modifications are protected by the same optimistic revision and writer lease rules; a conflicting writer receives an error.

## Implementation and acceptance boundary

The FUSE adapter is implemented. Its unit and database contract tests cover path validation, permissions, create/exclusive-create, random-offset writes, append conflicts, read-your-writes, truncate/extend, metadata, rename replacement, and open-handle rename. The dedicated kernel-mounted FUSE acceptance workflow provisions `/dev/fuse`, sets `REQUIRE_FUSE_MOUNT=1`, and exercises the adapter through the Linux kernel VFS. A missing device or failed mount is a hard failure in that workflow.

A missing host-level acceptance result must not be read as missing FUSE functionality: it means the completed adapter has not yet been verified against every target host's kernel, FUSE helper, service account and database deployment.

The repository-hosted mounted lifecycle acceptance has passed. That does not prove that every target host permits FUSE mounts. Before enabling writable FUSE in production, repeat the acceptance on the actual kernel, FUSE helper, service account, and database deployment. Exercise unmount with open handles, process termination, concurrent SFTP/FUSE writes, and recovery after an interrupted upload. Keep FUSE experimental until that host-level acceptance is recorded.

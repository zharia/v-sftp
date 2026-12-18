# CompactFS FUSE filesystem

The Linux FUSE adapter exposes one v-sftp account's CompactFS-backed virtual root as a local mount. It uses the same per-account CompactFS volume and storage contract as the SFTP server. Couchbase Lite is used only to resolve and authenticate the account; no filesystem data is read from or written to Couchbase Lite.

## Build and requirements

- Linux with kernel FUSE support and an accessible `/dev/fuse`.
- The `fusermount3` helper (normally supplied by `fuse3`).
- An existing, enabled account in the Couchbase Lite account store.
- A writable `FILESYSTEM_STORAGE_DIR` pointing at the same persistent volume used by the SFTP daemon. The daemon and standalone FUSE mount are mutually exclusive owners; they cannot run simultaneously.
- The account must have read and list permissions to mount. Write and delete operations are separately gated by account permissions.

The adapter is Linux-only. Other operating systems return an explicit unsupported-platform error.

## Mount

The command runs in the foreground:

```sh
mkdir -p /mnt/v-sftp/alice
v-sftp mount-fuse alice /mnt/v-sftp/alice
```

The historical `mount-couchbase-fuse` command remains as a compatibility alias, but it now mounts CompactFS. The command reads `STORAGE_DB_DIR`, `STORAGE_DB_NAME`, and `FILESYSTEM_STORAGE_DIR` from the same environment and optional `.env` file as the server. The mountpoint is made absolute, created if absent, and must be an empty directory. The adapter does not enable `allow_other`; kernel `default_permissions` checking is enabled in addition to v-sftp account and stored mode checks.

Unmount with:

```sh
fusermount3 -u /mnt/v-sftp/alice
```

SIGINT, SIGTERM, and SIGHUP trigger an orderly unmount. Because the mount process exclusively owns the account database and CompactFS volume, unmount it before starting or restarting the SFTP daemon.

## Supported operations

| Operation | Behaviour |
|---|---|
| Lookup / stat / getattr | Metadata-only CompactFS queries |
| Readdir | Indexed direct-child listing |
| Read | Range reads from CompactFS chunks |
| Create / write | Staged writes; publication on successful release |
| Read/write open | Reads see the handle's own staged writes |
| Append | Serialized per handle; stale concurrent append handles fail rather than merge |
| Flush / fsync | Persist staged chunks without publishing |
| Release | Atomically publish complete content and metadata |
| Truncate | Zero, shrink, and extend with zero-fill semantics |
| Chmod / timestamps | Supported through setattr |
| Mkdir / unlink / rmdir | Permission checked; rmdir refuses non-empty directories |
| Rename | Atomic file and subtree moves; file replacement and empty-directory replacement supported |
| O_EXCL create | Exclusive path reservation |

The SFTP daemon and standalone FUSE command each create their own CompactFS manager over the same on-disk account-volume layout. They are not concurrent adapters: the Couchbase Lite database lock and CompactFS raw-writeback lock enforce one owning process. Stop the SFTP daemon before mounting FUSE, and unmount FUSE before starting the daemon or running backup, restore, or migration. Data written through either mode is visible when ownership is handed over. A staged write is not visible as a completed file until successful release. A stale concurrent writer within the owning process fails at publication rather than silently creating mixed content.

## Permission and metadata model

- Account-level read, list, write, and delete permissions are enforced by the adapter.
- Stored owner permission bits are checked by the adapter. The kernel also applies the mounted file's mode bits through `default_permissions`.
- Files and directories are presented with the mounting daemon's UID and GID. chown/chgrp is unsupported.
- Symlinks, hard links, device nodes, sockets, FIFOs, xattrs, ACLs, and rename-exchange are unsupported.
- Replacing a non-empty directory is rejected. Cross-account and cross-filesystem moves are not supported.

## Consistency and failure behaviour

- FUSE writes are staged and published on successful handle release.
- `flush` and `fsync` persist staged chunks but do not publish the final namespace entry.
- A process crash or forced unmount may leave staged data. CompactFS recovery reclaims abandoned staging while retaining the last published file.
- A stale writer, expired lease, or conflicting concurrent update returns an error. Applications must handle failed writeback and retry the complete operation when appropriate.
- Atomic file replacement invalidates the kernel's cached `(parent,name)` entry after successful publication. Existing open descriptors continue to reference the old inode; a fresh path lookup resolves the newly published inode.
- SFTP and FUSE access the same CompactFS account volume. Concurrent modifications are subject to the same storage-level conflict rules.

## Acceptance boundary

The dedicated kernel-mounted FUSE acceptance workflow provisions `/dev/fuse` and exercises the actual writable filesystem path against CompactFS: create/write, random-offset replacement, fsync, verification that fsync does not publish before release, atomic publication on release, preservation of old open-inode snapshots, sparse extension, truncate, rename, unlink, remount and persistence. A missing device or failed mount is a hard failure in that workflow. This is repository-hosted functional qualification of writable FUSE, not merely a mount/unmount smoke test. It does not prove that every target host permits FUSE mounts or has equivalent kernel/helper/security configuration; production enablement still requires the same acceptance on the actual deployment kernel, FUSE helper, service account and mount policy.

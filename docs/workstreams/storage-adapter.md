## Directory metadata lifecycle hardening — 18 December 2026

Directory metadata updates now share the adapter's mutation/shutdown serialization, invalidate derived directory-list snapshots around durable metadata changes, and consistently reject updates after close with `os.ErrClosed`. Regression coverage verifies the post-close contract. Implementation/test head: `95c77064c39abd03a2c4952ecb2bbff67a25dd84`. Final-SHA CI is tracked in [the consolidated status](storage-adapter-status.md); do not infer success from cancelled intermediate runs.

# Workstream: CompactFS filesystem adoption

**Branch:** `workstream/storage-adapter`  
**Decision:** CompactFS is the standard filesystem engine for SFTP and Linux FUSE.  
**Account store:** Couchbase Lite is responsible for account and authentication records. Legacy-data migration is out of scope; seeded development data is disposable.

## Current architecture

1. SSH/SFTP authentication and account administration use the Couchbase Lite account store.
2. SFTP filesystem operations use `internal/storage/compactfs`.
3. Linux FUSE resolves the account through Couchbase Lite, then mounts the same on-disk CompactFS account volume used by SFTP.
4. The SFTP daemon owns one `compactfs.Manager` and shares each account engine across concurrent sessions. The standalone FUSE command creates its own manager, but it is an exclusive alternate process mode. The daemon and standalone FUSE command acquire the same non-blocking advisory lock at `STORAGE_DB_DIR/.v-sftp-process.lock`; backup and restore scripts acquire that same lock with `flock`. Optional migration utilities are not part of the production deployment path. The lock is opened without following symlinks and is released by the operating system on process exit. CompactFS raw-writeback locks remain an additional engine-level safeguard. Stop one owner before starting another.
5. Each account's CompactFS metadata, immutable objects and raw writeback live below `FILESYSTEM_STORAGE_DIR`, isolated by a hash of the account ID.
6. The CompactFS adapter preserves V-SFTP's staged writer contract: writes target private temporary inodes and successful close publishes by namespace rename.

## Implemented

- [x] Added the daemon-lifetime CompactFS manager and shared per-account engine lifecycle.
- [x] Routed production SFTP filesystem access through CompactFS.
- [x] Ported Linux FUSE to the shared CompactFS volumes; retained `mount-couchbase-fuse` only as a compatibility alias for `mount-fuse`.
- [x] Fixed FUSE read-after-write consistency after atomic publication by invalidating the kernel's cached `(parent,name)` dentry on successful writer release. Existing open handles retain their original inode.
- [x] Retained `v-sftp-migrate-filesystem` as an optional import utility for development/recovery scenarios; it is not part of the supported fresh-install production path or release acceptance.
- [x] The optional import utility verifies copied bytes and metadata and is covered by its own tests. No migration of seeded development data is required or planned for production.
- [x] The optional import utility preserves directory structure and modes; CompactFS's current filesystem contract does not expose directory timestamp updates.
- [x] Added CompactFS/FUSE adapter and kernel-mounted lifecycle coverage. Optional import-utility tests remain separate from production acceptance.
- [x] Updated storage diagnostics to distinguish CompactFS filesystem storage from Couchbase account-store health.
- [x] Updated backup/restore, container and Kubernetes configuration, release packaging, manuals, README and operator documentation for the two-store layout.
- [x] Hardened virtual-root confinement to reject every parent path component at both protocol and storage-adapter boundaries; aligned Linux FUSE and migration handling for valid POSIX backslash filenames.
- [x] Aligned SFTP rename authorization with delete+write permissions and honoured client-supplied mkdir modes.
- [x] Made failed SFTP/FUSE writer publication abort its staged inode and release its name reservation; added regression coverage.
- [x] Made FUSE ownership presentation consistent with the mounting service identity, explicitly rejected unsupported UID/GID changes, and corrected FUSE create flag handling.
- [x] Made SSH host-key creation a synced, atomic no-replace publication; bounded invalid authentication usernames before they enter the limiter.
- [x] Corrected packaged CompactFS storage paths, supervisor shutdown grace periods, JSON file logging, and container log persistence coverage.
- [x] Closed each migration account volume after that account's migration rather than retaining every account volume until the full migration ends.
- [x] Added shared cross-process ownership locking to the daemon and standalone FUSE mode; optional migration utilities inherit the lock through the Couchbase Lite engine. Backup/restore use the same lock file. Contention, crash release and process handover are covered by the consolidated validation.

## Data safety and operation

Production provisioning starts with a fresh Couchbase Lite account store and empty CompactFS filesystem root. Seeded development data is disposable. Legacy-data migration is explicitly out of scope and must not be treated as a production release prerequisite.

Backups must include the complete Couchbase Lite account database, all CompactFS account-volume directories, and the SSH host key. Both storage roots must be inside `V_SFTP_DATA_DIR` for the repository backup/restore scripts.

## Performance decision

The paired CompactFS/OpenSSH end-to-end run #7 (18 December 2026) shows large uploads at or above the OpenSSH baseline in several configurations: 16 MiB upload was 7.2% faster with one CPU and 18.9% faster with two CPUs; 1 MiB upload was 15.2% faster with two CPUs. Small uploads and downloads still trail OpenSSH. These results support adopting CompactFS as the standard filesystem engine; they do not claim that V-SFTP is faster than OpenSSH for every workload.

The paired CompactFS-versus-Couchbase storage microbenchmarks show CompactFS advantages in writes and warm directory listings, while Couchbase Lite retains read advantages in some tested paths. That is not a sufficient reason to retain Couchbase as the SFTP filesystem backend. The storage-engine decision is based on the complete storage architecture and measured end-to-end behaviour, not a claim of universal microbenchmark superiority.

## Operations

The operator troubleshooting, lock-conflict, disk-exhaustion, corruption, shutdown and restore-recovery procedures are in [the operations runbook](../OPERATIONS_TROUBLESHOOTING.md).

## Engineering audit

The controlling, itemised engineering findings and acceptance checklist are maintained in [docs/WORKSTREAM_AUDIT.md](../WORKSTREAM_AUDIT.md). The concise, reconciled [current status and remaining release gates](storage-adapter-status.md) distinguishes completed repository implementation from operator/legal/target-environment work. Close each item with evidence against the exact commit; historical CI runs do not close later changes.

## Current validated baseline — 18 December 2026

See [the current status reconciliation](storage-adapter-status.md) for the latest branch/code SHAs, benchmark disposition and remaining work.

Runtime/test baseline: `94aa75f904afc09603a5e636a08d4ca5059419ca`.

- Core CI: [#50274222045](https://github.com/zharia/v-sftp/actions/runs/50274222045) — passed.
- SFTP integration including real-daemon SIGTERM during active upload, clean restart and SIGINT: [#50274221850](https://github.com/zharia/v-sftp/actions/runs/50274221850) — passed.
- OpenSSH client interoperability: [#50273692509](https://github.com/zharia/v-sftp/actions/runs/50273692509) — passed.
- Container persistence/hardening: [#50274221913](https://github.com/zharia/v-sftp/actions/runs/50274221913) — passed.
- Kubernetes schema/image: [#50274221889](https://github.com/zharia/v-sftp/actions/runs/50274221889) — passed.
- Live kind PVC backup/restore: [#50274221799](https://github.com/zharia/v-sftp/actions/runs/50274221799) — passed.
- Debian package validation: [#50274221862](https://github.com/zharia/v-sftp/actions/runs/50274221862) — passed.
- Go vulnerability scan and licence inventory: [#50274222054](https://github.com/zharia/v-sftp/actions/runs/50274222054) — passed.
- Kernel-mounted FUSE: [#50273332007](https://github.com/zharia/v-sftp/actions/runs/50273332007) — passed on the repository runner; target-host approval is separate.

Production approval remains withheld pending operator backup policy, Couchbase Lite C Community binary distribution clearance, independent review, target CSI restore and representative hardware capacity/soak. Writable FUSE remains experimental and separately approved. See [the engineering audit](../WORKSTREAM_AUDIT.md), [production checklist](../PRODUCTION_GO_LIVE.md) and [dependency/security review](../DEPENDENCY_SECURITY_REVIEW.md).

## Branch and release policy

Work only on `workstream/storage-adapter`. Do not create a new branch or pull request. Do not promote to the default branch without explicit authorisation. CI results must be reported against the exact tested commit; queued, cancelled and superseded runs are not passes.


## Completion record

The final lifecycle correction and all nine final-SHA CI/acceptance workflows passed. The detailed test matrix, paired benchmark evidence, 32-volume capacity envelope and remaining external release approvals are maintained in [the consolidated status](storage-adapter-status.md).

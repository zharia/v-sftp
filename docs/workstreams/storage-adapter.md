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

The controlling, itemised engineering findings and acceptance checklist are maintained in [docs/WORKSTREAM_AUDIT.md](../WORKSTREAM_AUDIT.md). Close each item with evidence against the exact commit; historical CI runs do not close later changes.

## Consolidated validation

Repository-hosted implementation and acceptance are complete. The production implementation SHA is `e3732f4130ddd83b8183c4207a5e0de231effb9a`; the final cross-process lock regression and Core CI SHA is `46bbea31908e808b0f051b4fe5f31f05d2dc6267`. The live Kubernetes readiness workflow uses runner-side port-forwarding because the production image intentionally contains no curl/wget.

### Passed repository evidence

- Core CI, including Couchbase Lite and CompactFS race checks, vet, full compilation and independent-process lock contention: [#50254727189](https://github.com/zharia/v-sftp/actions/runs/50254727189) — passed.
- SFTP integration and storage recovery: [#50252751844](https://github.com/zharia/v-sftp/actions/runs/50252751844) — passed, including backup/restore regression and transfer metrics.
- OpenSSH client interoperability: [#50254727097](https://github.com/zharia/v-sftp/actions/runs/50254727097) — passed.
- Kernel-mounted FUSE lifecycle: [#50252143253](https://github.com/zharia/v-sftp/actions/runs/50252143253) — passed.
- Container persistence and non-root runtime: [#50254727063](https://github.com/zharia/v-sftp/actions/runs/50254727063) — passed.
- Kubernetes schema and image validation: [#50254727071](https://github.com/zharia/v-sftp/actions/runs/50254727071) — passed.
- Kubernetes live deployment and cold PVC backup/restore: [#50254727066](https://github.com/zharia/v-sftp/actions/runs/50254727066) — passed on disposable kind, including readiness, SFTP write, restore and host-key verification.
- Debian package validation: [#50252751665](https://github.com/zharia/v-sftp/actions/runs/50252751665) — passed.

The earlier failed attempts and their corrections are recorded in the controlling audit. The first Kubernetes acceptance failure was a workflow assumption that `curl` existed inside the minimal production image; both readiness checks now use runner-side port-forwarding. The image was not enlarged to accommodate the test harness.

### Remaining production gates

Passing repository CI does not approve production. The target CSI/storage class, target-host FUSE kernel/distribution and operational handover, representative hardware capacity and sustained soak, independent dependency/security review, Debian upgrade/removal, target monitoring access controls/alerts, and operator-approved RPO/RTO/encryption/retention remain external or release-owner decisions. See `docs/WORKSTREAM_AUDIT.md` and `docs/PRODUCTION_GO_LIVE.md` for the controlling registers.

## Branch and release policy

Work only on `workstream/storage-adapter`. Do not create a new branch or pull request. Do not promote to the default branch without explicit authorisation. CI results must be reported against the exact tested commit; queued, cancelled and superseded runs are not passes.

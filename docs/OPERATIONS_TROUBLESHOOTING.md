# Operations and troubleshooting

This runbook applies to the supported single-process Linux deployment: one v-sftp daemon, one Couchbase Lite account store, one CompactFS account-volume root and one persistent SSH host key. Standalone FUSE is an exclusive alternate owner. Do not run the daemon, FUSE, backup or restore concurrently against the same stores.

## First-response rules

1. Preserve the complete data directory. Do not delete lock files, CompactFS objects, raw-writeback state, bbolt files or Couchbase Lite files to "unstick" the service.
2. Record the exact error, timestamp, service version, branch/release SHA, filesystem capacity and host-key fingerprint.
3. Stop the daemon before cold backup, restore, storage repair or direct inspection of database files.
4. Prefer restoring a complete, verified data-directory snapshot over manually editing one store. The account database, CompactFS volumes and host key form one recovery unit.
5. If the integrity of the store is uncertain, keep the service stopped until a verified restore or explicit recovery decision is made.

## Process-lock conflict

The account database lock is `STORAGE_DB_DIR/.v-sftp-process.lock`. Each opened account volume also owns its raw-writeback lock. These are advisory kernel locks: a file remaining on disk does not mean the lock is held.

Inspect owners without modifying the lock files:

```sh
systemctl status v-sftp.service
pgrep -a -f 'v-sftp|mount-fuse'
sudo lsof /var/lib/v-sftp/storage/.v-sftp-process.lock
```

- If the daemon is active, stop it and wait for its process to exit before starting FUSE or backup/restore.
- If a FUSE mount is active, unmount it cleanly and verify its process exited.
- If no owner remains, kernel locks are released automatically after process death or host restart. Retry the operation; do not remove the lock file. Removing a live lock pathname can create two distinct lock inodes and defeat mutual exclusion.
- A permission, symlink or hard-link rejection is a storage-directory integrity issue. Correct ownership/modes only after stopping all owners; do not bypass the validation.

## Disk exhaustion and failed writes

Check both the containing filesystem and the product's durable subdirectories:

```sh
df -h /var/lib/v-sftp
df -i /var/lib/v-sftp
sudo du -xhd2 /var/lib/v-sftp
```

Stop new transfers or stop the service if the filesystem is full. Free capacity outside the live v-sftp data tree or expand the volume. Do not remove raw-writeback files, immutable chunks, metadata databases or staging files manually: they may be required to recover an acknowledged write. Once capacity is available, restart and verify readiness, account lookup, and representative file reads/writes. If database or filesystem errors persist, take a cold copy of the complete data directory and restore a known-good backup.

## CompactFS volume errors or suspected corruption

1. Withdraw traffic and stop v-sftp.
2. Confirm no standalone FUSE mount or maintenance process remains.
3. Preserve a cold copy of the complete data directory before attempting recovery.
4. Run the read-only `v-sftp doctor` / storage diagnostics available in the installed version and retain their output.
5. If recovery cannot establish a consistent namespace and object set, restore the complete backup. Do not copy individual chunks or metadata files between versions or accounts.
6. Restart only after the account database, CompactFS root and host key have been restored together. Verify account inventory, permissions, representative file contents and the served host-key fingerprint.

## Backup failure

A supported backup is cold. Stop the service and all FUSE mounts first. The backup utility also checks the shared process lock and fails if an owner remains. Confirm:

- `V_SFTP_DATA_DIR` is an existing real directory, not a symlink.
- The Couchbase Lite and CompactFS roots are inside it and have mode `0700`.
- The host private key is a regular file with mode `0600`.
- The archive destination is outside the live data directory, on a protected filesystem, and its parent is not group/world writable.
- The archive and SHA-256 sidecar are both present and the checksum verifies.

A successful archive command is not a recovery rehearsal. Periodically restore into a clean environment and verify users, permissions, files, metadata and host identity. Encrypt backups at rest and restrict access: they contain user data, account records and the SSH private host key.

## Restore interrupted or failed

The restore utility stops an active systemd service and leaves it stopped. HUP, INT and TERM during the directory-swap window attempt to reinstate the original tree. SIGKILL, kernel failure and power loss cannot be trapped.

Before restarting after an interrupted restore:

1. Confirm the daemon and all FUSE processes are stopped.
2. Inspect the configured data path and any sibling `.pre-restore.*` directory.
3. If the data path is absent and the original tree is present under the matching `.pre-restore.*` name, verify it is the original data tree and move it back to the exact `V_SFTP_DATA_DIR` path.
4. Do not delete the retained pre-restore tree until the restored service has passed account, filesystem and host-key verification.
5. If both trees exist or their provenance is unclear, preserve both and escalate; do not guess which is authoritative.

The directory swap is not power-fail atomic. Keep the service stopped and prevent any new daemon/FUSE process from starting throughout restore.

## Graceful shutdown or stuck sessions

The daemon withdraws readiness and stops accepting new SSH connections, allows a bounded drain, then closes remaining transports and waits for handler exit before closing storage. `SFTP_SHUTDOWN_GRACE_SECONDS` defaults to 20 seconds and accepts 1–30 seconds; values above 30 are rejected so shutdown remains inside the documented 45-second supervisor deadline. systemd and documented container/Kubernetes profiles allow 45 seconds.

```sh
systemctl stop v-sftp.service
systemctl is-active v-sftp.service
journalctl -u v-sftp.service --since '-10 minutes'
```

If shutdown exceeds the supervisor grace period, inspect the active session and storage logs before escalating. Do not start another daemon against the same stores while the old process remains alive. If emergency SIGKILL is unavoidable, process locks are released by the kernel when the process exits; the lock files themselves may remain and should not be removed. On next start, allow CompactFS recovery to run under exclusive ownership and verify the last committed file versions.

## SSH host identity

A missing or invalid host key must not be replaced silently. Restore the key from the same cold backup as the account and filesystem stores, then compare its public-key fingerprint with the recorded deployment inventory. If compromise is suspected, execute a planned rotation and update client trust stores; changing file permissions does not revoke a compromised key. See [SSH host-key operations](SSH_HOST_KEY_OPERATIONS.md).

## Metrics and alerting

Scrape the private `GET /metrics` endpoint on the health listener. It exports low-cardinality counters for accepted/rejected/active SSH connections, authentication outcomes, SFTP read/write bytes, active staged writers, writer publication failures and cumulative close latency, plus observed storage and account-database errors, and total/free bytes and inodes for both storage roots. It deliberately omits usernames, addresses, account IDs, filenames and paths. Build alerts around sustained readiness failure, rising authentication failures, non-zero publication failures, storage/database errors, active-writer accumulation and low available bytes/inodes reported by `v_sftp_storage_available_bytes` and `v_sftp_storage_available_inodes`. Metrics are process-local counters and reset on restart; use the external monitoring system for retention and alert state. Do not expose port 8081 publicly.


### Measured CompactFS per-volume descriptor budget

The repository capacity acceptance on 18 December 2026 opened 32 account volumes (4 MiB configured raw cache each; 128 MiB aggregate configured cache) and recorded:

- RSS increase: 16,154,624 bytes.
- Open-FD increase: 8,256.
- Open metadata DB descriptors: 32.
- Open raw-writeback descriptors: 8,224 (256 pre-opened shard-directory descriptors plus the per-volume lock descriptor).
- Goroutine increase: 352.
- Disk footprint for the synthetic 32-file workload: metadata 1,048,576 bytes; immutable objects 1,966,080 bytes; raw writeback 1,969,344 bytes.

Evidence: Storage backend benchmarks #50334449835, artifact `compactfs-capacity-envelope-bf07b2bb1f0afb84fb39d807c1281fcb7f15e7b7`. This is a GitHub-hosted Linux baseline, not a production hardware capacity guarantee.

The raw-writeback implementation retains 256 directory handles per open account volume. The daemon now validates RLIMIT_NOFILE at startup against the configured volume count, 256 SSH connection slots and a service reserve. With the default 32 volumes the required soft limit is 9,024. The Debian systemd unit sets `LimitNOFILE=65536`. For custom service managers/containers, provision an equivalent soft limit; otherwise reduce `FILESYSTEM_MAX_OPEN_VOLUMES`. The daemon fails at startup rather than accepting a configuration that will exhaust descriptors under normal volume admission.

## Capacity and support boundary

The default SSH admission limits are 256 simultaneous unauthenticated/authenticated TCP connections globally and 8 authenticated SSH connections per account (`MAX_SESSIONS_PER_ACCOUNT`). Authentication attempts are rate-limited per source address and account (`AUTH_ATTEMPT_LIMIT`). Tune these only after reviewing CPU, memory and storage capacity. The default manager limit is 32 retained account volumes, with a 4 MiB raw-writeback cache per volume (128 MiB configured aggregate raw-cache budget). These are configuration bounds, not total process-memory estimates. Couchbase Lite, metadata indexes, Go runtime, active readers/writers, kernel caches and file descriptors add overhead. The manager fails closed when the volume limit is reached; it does not evict a potentially active volume. Increase the limit only after representative measurement of resident memory, file descriptors, database handles and concurrent account activity.

### Verified workload envelope (not hard resource ceilings)

The repository acceptance suite has exercised a 16 MiB transfer, 300 small files, Unicode names, a 12-component path, a 64 MiB sparse logical file, concurrent independent sessions and same-account writer reservation. These are tested workloads, not promises that larger directories or files have been capacity-tested.

Admission bounds are 256 concurrent SSH connections globally and 8 authenticated sessions per account by default. One active staged writer is reserved per pathname; independent paths may be written concurrently. The daemon retains at most 32 account volumes per process by default and fails closed at the limit. There is no per-account byte quota, file-count quota or hard directory-entry ceiling. Total storage consumption is bounded by the provisioned filesystem and must be monitored by bytes and inodes. Do not treat the acceptance workload as a substitute for target-hardware capacity and soak testing.

The supported release artifacts are Linux amd64. RPM, Nix, Windows, macOS and non-amd64 artifacts are not supported. Writable FUSE remains separately gated from SFTP service approval. Multiple server processes or replicas sharing the same stores are not supported.

## Operator policy record

The deployment owner must complete and approve these values before production use; they cannot be inferred from repository defaults:

| Policy | Approved value |
|---|---|
| Backup frequency | __________________ |
| Recovery point objective (RPO) | __________________ |
| Recovery time objective (RTO) | __________________ |
| Encryption method and key owner | __________________ |
| Off-host destination and access-control owner | __________________ |
| Retention schedule and deletion authority | __________________ |
| Restore rehearsal frequency and evidence location | __________________ |
| Incident escalation owner | __________________ |

Record the approved values in the operational change record and test a restore against the stated RPO/RTO. Do not treat the presence of a backup script as a defined backup service.


## CompactFS descriptor and capacity envelope

The default service configuration permits 32 open account volumes with a 4 MiB raw writeback cache per volume. The repository-runner envelope test (Storage backend benchmarks #50334449835, artifact `17244840992`) measured 8,265 open file descriptors, 354 goroutines and a 15.4 MiB RSS increase after opening and writing one file in each volume. The measured on-disk footprint was approximately 1 MiB metadata, 1.875 MiB immutable objects and 1.878 MiB raw writeback. This is a controlled acceptance observation, not a universal hardware capacity guarantee.

The packaged systemd unit sets `LimitNOFILE=65536`. The daemon validates the soft RLIMIT_NOFILE against a calculated budget before opening listeners; the default 32-volume configuration requires 9,024 descriptors. If changing `FILESYSTEM_MAX_OPEN_VOLUMES` or `FILESYSTEM_RAW_CACHE_BYTES`, reassess descriptor, memory and disk capacity together; do not raise the volume cap without a corresponding file-descriptor budget. Container/orchestrator deployments must likewise provide a nofile limit above the measured process requirement. Production hardware still requires a sustained soak and disk-full/quota policy validation.


## Disk-full and quota exhaustion

CompactFS does not impose per-account byte, inode or directory-entry quotas. The host filesystem/PVC is the capacity boundary; monitor both free bytes and free inodes and alert before exhaustion. Do not assume the SFTP daemon will reserve space for a complete upload.

- A staged upload that receives `ENOSPC` during WRITE or `EDQUOT` during a writeback sync fails and must be aborted; the previously published destination remains intact. Regression coverage: `TestDiskCapacityErrorsPropagateAndNeverPublishFailedUpload`.
- Capacity errors are propagated without being rewritten as generic I/O success: `TestCompactErrorMappingPreservesCapacityFailures`.
- If the namespace metadata sync fails after the atomic rename, `Writer.Close` returns the sync error, but the in-process namespace may already expose the replacement. Treat the result as an **ambiguous commit**: inspect the destination before retrying; never blindly replay a replacement upload. A restart runs CompactFS recovery and resolves durable namespace state according to the fsync boundary.
- Backup archive/checksum publication uses temporary files and publishes final names only after successful completion. An archive-generation failure must leave neither a final archive nor a final checksum; this is covered by the injected backup failure case in `TestColdBackupRestoreRoundTrip`.
- When space is exhausted, restore free capacity first, then inspect the target and available backup state. Do not delete raw-writeback or immutable-object files manually; they participate in the recovery/reference protocol.


## Prometheus alert rules

A portable Prometheus rule group is provided at `deploy/monitoring/v-sftp-alerts.yaml`. It covers scrape-target unavailability, low free bytes/inodes, account-database errors, storage errors, failed staged publications and sustained staged-writer pressure. The thresholds are conservative starting points, not a service-level agreement; tune them to the deployment's provisioned capacity and client concurrency.

The current metric contract exposes active staged-writer count, not exact staged-byte growth. `VSFTPStagedWriterPressure` is therefore a concurrency-pressure signal, not a byte-growth alarm. Capacity alerts use filesystem free-byte and free-inode gauges. Do not expose the metrics/health listener publicly; restrict it to the monitoring network and use authenticated/private scrape paths at the ingress or network-policy layer.

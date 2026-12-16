# v-sftp backup and restore

## Scope and consistency

A v-sftp installation has three durable local components:

- Couchbase Lite C filesystem database and its database-resident blobs under `STORAGE_DB_DIR`.
- SQL account/authentication database when SQLite is selected (`DB_DSN`).
- SSH host identity at `HOST_KEY_PATH`.

The supported backup is a **cold backup of the complete data directory**. Couchbase Lite C explicitly requires the database to be closed before copying its complete `.cblite2` directory; copying a live database directory or selected files is not supported. The backup scripts therefore acquire the same advisory process lock as the server and FUSE mount, and refuse to proceed while an owner holds it. <https://production.docs.couchbase.com/couchbase-lite/current/c/database.html>

For PostgreSQL account storage, PostgreSQL is external to this data directory. Back it up separately using PostgreSQL-native backup tooling and coordinate the backup point with the v-sftp data-directory backup. The two backups must represent a consistent recovery point.

## Linux host backup

Run as root, writing to a separate protected filesystem or backup target:

```sh
systemctl stop v-sftp.service
bash scripts/v-sftp-backup.sh /secure-backups/v-sftp-$(date -u +%Y%m%dT%H%M%SZ).tar.gz
systemctl start v-sftp.service
systemctl is-active --quiet v-sftp.service
```

The backup script itself takes the Couchbase Lite process lock for the complete archive operation. It includes the whole data directory, preserves numeric ownership, ACLs and extended attributes, verifies the tar stream, and writes a SHA-256 sidecar. Keep backups encrypted at rest and restrict access: they contain user data, account records (for SQLite deployments), and the SSH host private key.

## Linux host restore

Restore is destructive to the current data directory. The script stops an active systemd service, validates the checksum and archive paths, extracts to a staging directory, verifies the Couchbase Lite database directory and host key, and swaps the restored tree into place. It retains the pre-restore tree beside the restored directory for rollback.

```sh
bash scripts/v-sftp-restore.sh /secure-backups/v-sftp-YYYYMMDDTHHMMSSZ.tar.gz
systemctl start v-sftp.service
v-sftp service readiness
v-sftp doctor
```

For containers or non-systemd hosts, stop **every** v-sftp server and FUSE process before restore. The advisory lock prevents restore while an existing owner is alive, but the operator must prevent a new process from starting during the directory swap. Do not mount the database directory into multiple pods or processes.

After restore, verify the account database, Couchbase readiness, host-key fingerprint, representative file content, SFTP read/write, and logs. Restore rewinds the local filesystem database and local SQLite account database to the backup point; it does not restore external PostgreSQL, secrets, Kubernetes objects, or external identity systems.

## Kubernetes cold backup and restore

The workload must be quiesced because Couchbase Lite's backup is cold. Use the same PVC and the exact same single-replica image; do not take a live file copy from the running Pod.

1. Record the current Deployment image, PVC, namespace and SSH host-key fingerprint.
2. Scale the Deployment to zero and wait until its Pod has terminated.
3. Mount the PVC in a temporary maintenance Pod running the same v-sftp image with its entrypoint overridden. Use a read-only mount for backup and a read/write mount for restore.
4. Stream a tar archive of the complete `/var/lib/v-sftp` volume to protected backup storage. Never copy individual files from the `.cblite2` directory.
5. For restore, verify the SHA-256 sidecar first, stop/remove the maintenance Pod, mount the PVC read/write in a maintenance Pod, and extract the complete archive. Delete the maintenance Pod before scaling the Deployment back to one.
6. Wait for readiness, run `v-sftp doctor`, verify the host-key fingerprint and perform an SFTP content read/write test.

The cluster operator is responsible for protecting the archive, separately backing up external PostgreSQL if used, and ensuring no other Pod mounts the PVC during maintenance. The deployment remains single-replica with `Recreate` strategy.

## Recovery limitations

- The process lock enforces single-process ownership; it is not a distributed lock.
- A backup cannot be made safely while SFTP or FUSE owns the database directory.
- Restoring only Couchbase Lite without the corresponding account database and host key is not a complete service restore.
- A restored backup is a point-in-time rewind, not a merge.
- Test restores regularly; a successful archive creation alone does not prove recoverability.

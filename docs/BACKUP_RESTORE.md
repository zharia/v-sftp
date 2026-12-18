# v-sftp backup and restore

## Scope and consistency

A v-sftp installation has three durable local components:

- Couchbase Lite C account database under `STORAGE_DB_DIR`, containing account documents, username indexes and the account-ID sequence.
- CompactFS filesystem tree under `FILESYSTEM_STORAGE_DIR`, containing each account's bbolt namespace metadata, immutable chunk objects and raw-writeback recovery state.
- SSH host identity at `HOST_KEY_PATH`.

The supported backup is a **cold backup of the complete data directory**. The data root must not be group/world writable; the account database and CompactFS storage roots must be private directories (`0700`); host private keys must be `0600`. Couchbase Lite C explicitly requires the database to be closed before copying its complete `.cblite2` directory; copying a live database directory or selected files is not supported. The backup scripts therefore acquire the same advisory process lock as the server and FUSE mount, and refuse to proceed while an owner holds it. <https://production.docs.couchbase.com/couchbase-lite/current/c/database.html>

For the scripts to produce a complete local backup, `V_SFTP_DATA_DIR` must be an existing real directory (not a symlink), and `STORAGE_DB_DIR`, `FILESYSTEM_STORAGE_DIR` and `HOST_KEY_PATH` must resolve to paths inside it. The scripts refuse to create or restore an incomplete backup when either path is outside the data directory. Production provisioning uses a fresh Couchbase Lite account store and CompactFS filesystem root. Seeded development data is disposable; this runbook does not prescribe legacy-data migration.

## Linux host backup

Run as root, writing to a separate protected filesystem or backup target whose canonical parent directory is not group/world-writable (for example, mode `0700` or `0750`):

```sh
sudo systemctl stop v-sftp.service
sudo bash /usr/lib/v-sftp/v-sftp-backup.sh /secure-backups/v-sftp-$(date -u +%Y%m%dT%H%M%SZ).tar.gz
sudo systemctl start v-sftp.service
systemctl is-active --quiet v-sftp.service
```

The packaged utilities are installed at `/usr/lib/v-sftp/v-sftp-backup.sh` and `/usr/lib/v-sftp/v-sftp-restore.sh`; the runbook is installed under `/usr/share/doc/v-sftp/` (Debian may compress documentation files). From a source checkout, invoke the corresponding `scripts/` file with `bash`. Both utilities require root. The backup utility takes the shared storage process lock for the complete archive operation without truncating the lock file. It validates both storage roots and includes the whole data directory, preserving numeric ownership, ACLs and extended attributes; it verifies the tar stream and rejects symlinks, hard links and special nodes before publishing an archive, so the backup utility cannot produce an archive that its own restore utility will refuse. It writes a SHA-256 sidecar. Keep backups encrypted at rest and restrict access: they contain user data, account records and the SSH host private key.

## Encrypted cold backups (recommended for production)

The backup utility supports recipient-based encryption with [age](https://age-encryption.org/). Install the age CLI on the backup host and provision a recipient public key through the secret-management system; do not store the recipient's private identity on the server being backed up.

Set V_SFTP_BACKUP_RECIPIENT to the age public recipient and V_SFTP_BACKUP_REQUIRE_ENCRYPTION=1, then run:

    sudo --preserve-env=V_SFTP_BACKUP_RECIPIENT,V_SFTP_BACKUP_REQUIRE_ENCRYPTION \
      bash /usr/lib/v-sftp/v-sftp-backup.sh \
      /secure-backups/v-sftp-YYYYMMDDTHHMMSSZ.tar.gz.age

When V_SFTP_BACKUP_REQUIRE_ENCRYPTION=1, backup fails closed unless a recipient is configured. The utility encrypts the completed archive before publishing it and calculates the SHA-256 sidecar over the encrypted artifact. The temporary plaintext archive is private (umask 077) and removed after publication. Without the mandatory setting, an unencrypted archive remains possible for development; production schedules should set the requirement explicitly.

Restore requires the separately escrowed age identity. Verify the encrypted archive checksum, decrypt it to a private temporary location, then create a checksum for the authenticated plaintext archive before invoking the normal restore utility:

    cd /secure-backups
    sha256sum --check v-sftp-YYYYMMDDTHHMMSSZ.tar.gz.age.sha256
    umask 077
    age --decrypt --identity /secure-keys/v-sftp-backup-identity.txt \
      --output /secure-restore/v-sftp-YYYYMMDDTHHMMSSZ.tar.gz \
      v-sftp-YYYYMMDDTHHMMSSZ.tar.gz.age
    cd /secure-restore
    sha256sum v-sftp-YYYYMMDDTHHMMSSZ.tar.gz > v-sftp-YYYYMMDDTHHMMSSZ.tar.gz.sha256
    sudo bash /usr/lib/v-sftp/v-sftp-restore.sh \
      /secure-restore/v-sftp-YYYYMMDDTHHMMSSZ.tar.gz

Keep the identity outside the backup archive, restrict it to the restore operators (0600), and maintain an independently tested recovery copy. The repository cannot choose the organisation's age recipient, private-key escrow, off-host destination, retention schedule, access-control policy, RPO or RTO. Those remain operator-owned go-live decisions. A local encrypted archive alone is not an off-host backup.

## Linux host restore

Restore is destructive to the current data directory. The script requires a regular, non-symlink archive and checksum in a non-group/world-writable directory, stops an active systemd service, validates the checksum and archive paths, rejects symlinks/hard links and special filesystem nodes, extracts to a staging directory, verifies the Couchbase Lite account database, CompactFS filesystem directory and host key, locks the staged storage owner file, and swaps the restored tree into place. It retains the pre-restore tree beside the restored directory for rollback. HUP, INT and TERM during the two-rename installation window trigger an automatic attempt to put the original tree back before staging cleanup. SIGKILL, kernel failure or power loss cannot be trapped; if the data directory is absent after such an interruption, do not start v-sftp. Inspect the matching `/var/lib/v-sftp.pre-restore.*` directory and restore the intended original tree to `V_SFTP_DATA_DIR` before restarting. If systemd was running the service, restore stops it and deliberately leaves it stopped so the operator can verify the restored state before starting it.

```sh
sudo bash /usr/lib/v-sftp/v-sftp-restore.sh /secure-backups/v-sftp-YYYYMMDDTHHMMSSZ.tar.gz
sudo systemctl start v-sftp.service
v-sftp service readiness
v-sftp doctor
```

For containers or non-systemd hosts, stop **every** v-sftp server and FUSE process before restore. The advisory lock prevents restore while an existing owner is alive. Keep the service stopped and prevent any new daemon or FUSE process from starting until the restore script exits; the script also locks the restored storage-owner file before installing the staged tree. Do not mount the database directory into multiple pods or processes.

After restore, verify account lookup and administration, account-database readiness, CompactFS volume recovery, host-key fingerprint, representative file content, SFTP read/write, and logs. Restore rewinds the account database and CompactFS filesystem tree together to the backup point; it does not restore secrets, Kubernetes objects, or external identity systems.

## Kubernetes cold backup and restore

The workload must be quiesced because Couchbase Lite's backup is cold. Use the same PVC and the exact same single-replica image; do not take a live file copy from the running Pod.

1. Record the current Deployment image, PVC, namespace and SSH host-key fingerprint.
2. Scale the Deployment to zero and wait until its Pod has terminated.
3. Mount the PVC in a temporary maintenance Pod running the same v-sftp image with its entrypoint overridden. Use a read-only mount for backup and a read/write mount for restore.
4. Stream a tar archive of the complete `/var/lib/v-sftp` volume to protected backup storage. Never copy individual files from the `.cblite2` directory.
5. For restore, verify the SHA-256 sidecar first, stop/remove the maintenance Pod, mount the PVC read/write in a maintenance Pod, and extract the complete archive. Delete the maintenance Pod before scaling the Deployment back to one.
6. Wait for readiness, run `v-sftp doctor`, verify the host-key fingerprint and perform an SFTP content read/write test.

CI exercises this procedure on a disposable kind cluster: it creates an SFTP account and file, takes a cold PVC archive while the Deployment is scaled to zero, changes the file through SFTP, restores the archive, then verifies the original file, account and host-key identity. The archive includes both the Couchbase Lite account database and CompactFS account volumes. This validates the repository's single-PVC recovery path, not the target cluster's CSI implementation. The cluster operator remains responsible for protecting the archive and ensuring no other Pod mounts the PVC during maintenance. The deployment remains single-replica with `Recreate` strategy.

## Recovery limitations

- The process lock enforces single-process ownership; it is not a distributed lock.
- A backup cannot be made safely while SFTP or FUSE owns the account database directory or while CompactFS account volumes are open.
- Restoring the account database and CompactFS volumes without the corresponding SSH host key is not a complete service restore.
- A restored backup is a point-in-time rewind, not a merge.
- Test restores regularly; a successful archive creation alone does not prove recoverability.

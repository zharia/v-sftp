# SSH Host-Key Operations

The SSH host key is the server's durable cryptographic identity. Clients pin or remember its public key; replacing it is a security-sensitive maintenance operation, not routine file cleanup.

## Storage requirements

- Keep `HOST_KEY_PATH` on persistent storage.
- The service account must own the key and its parent directory.
- On Unix, the private key must be a regular file with no group/world permissions (normally mode `0600`).
- Do not place the private key in source control, container images, public backups, logs, or a Nix store.
- Back up the private key only to encrypted, access-controlled storage.
- Preserve the key across package upgrades and ordinary uninstall/reinstall operations.

v-sftp creates a missing Ed25519 host key atomically, flushes the file, and syncs the containing directory on Unix. It refuses symlinks, non-regular files, malformed keys, and existing keys with broad Unix permissions. It does not silently replace an invalid or missing-on-disk key.

## Verify the active identity

Run as an account permitted to read the key:

```sh
ssh-keygen -y -f /path/to/host_key
```

Compare the resulting public key fingerprint with the fingerprint distributed to clients or recorded in the deployment inventory.

## Backup

1. Stop v-sftp or otherwise ensure the key is not being replaced.
2. Copy the private key to the approved encrypted backup location.
3. Preserve owner and restrictive permissions.
4. Verify that the backup can be read and that its public-key fingerprint matches the active identity.
5. Record the backup location and access procedure without recording the private key itself.

## Planned rotation

1. Announce the host-key change to clients and operators. Expect host-key pinning warnings until clients receive the new trusted fingerprint.
2. Stop the service.
3. Back up the current key as described above.
4. Generate a new Ed25519 private key in a protected temporary location:

   ```sh
   umask 077
   ssh-keygen -q -t ed25519 -N '' -f /secure/path/host_key.new
   chmod 600 /secure/path/host_key.new
   ```

5. Verify the new public key and fingerprint:

   ```sh
   ssh-keygen -y -f /secure/path/host_key.new
   ssh-keygen -lf <(ssh-keygen -y -f /secure/path/host_key.new)
   ```

6. Place the new key at the configured `HOST_KEY_PATH`, preserving service ownership and mode. Use a same-filesystem atomic rename where possible.
7. Start v-sftp and verify the served host-key fingerprint from an independent client.
8. Update the trusted host-key inventory and client pinning through the approved change process.
9. Retain the old key in encrypted backup for the defined rollback window; do not leave it in the active key path.

## Rollback

Stop v-sftp, restore the previous private key atomically to `HOST_KEY_PATH`, restore owner and mode, verify its fingerprint, and restart. Notify clients if they have already accepted the rotated key.

## Recovery and incident response

If the key is missing, malformed, unexpectedly changed, or has insecure permissions, v-sftp fails closed rather than silently generating a replacement over an existing path. Stop the service, investigate the cause, restore the verified backup or execute the planned rotation procedure, and then restart.

A suspected private-key disclosure requires immediate rotation and client trust-store updates. Merely changing file permissions does not revoke a compromised key.

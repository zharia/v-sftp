# Packaging and releases

## Supported release artifacts

A version tag (`vX.Y.Z`) starts the Release packages workflow. The current native release target is **Linux amd64**. GoReleaser builds a Linux archive and Debian package with CGo enabled and the pinned Couchbase Lite C 4.1.3 development/runtime packages installed. SHA-256 checksums are generated.

RPM, macOS, Windows and non-amd64 release artifacts are not currently supported. Do not infer support from the fact that Go itself can cross-compile to those targets; the Couchbase Lite C native runtime must also be packaged and validated.

Create a release only from a verified commit:

```sh
git tag -s vX.Y.Z -m "v-sftp vX.Y.Z"
git push origin vX.Y.Z
```

## Debian package installation

The v-sftp Debian package dynamically links to Couchbase Lite C. Configure Couchbase's official APT repository and install the matching runtime before installing v-sftp:

```sh
curl -fsSLO https://packages.couchbase.com/releases/couchbase-release/couchbase-release-1.0-noarch.deb
sudo dpkg -i couchbase-release-1.0-noarch.deb
sudo apt-get update
sudo apt-get install libcblite-community=4.1.3-2
sudo apt-get install ./v-sftp_VERSION_amd64.deb
```

The package declares `libcblite-community` as a runtime dependency. The development package is required only when building from source.

The package installs `/usr/bin/v-sftp`, the systemd unit, an example environment file, manual pages (including the legacy account importer (non-production tooling)), cold backup/restore utilities under `/usr/lib/v-sftp/`, and the recovery runbook under `/usr/share/doc/v-sftp/`. Invoke the utilities with `sudo bash /usr/lib/v-sftp/v-sftp-backup.sh ...` and `sudo bash /usr/lib/v-sftp/v-sftp-restore.sh ...`; they require a stopped server and a cold Couchbase Lite database. Review `/etc/v-sftp/v-sftp.env`, then:

```sh
sudo systemctl enable --now v-sftp
sudo systemctl status v-sftp
```

The service stores account documents, username indexes and account identity data in Couchbase Lite under `/var/lib/v-sftp/storage`; CompactFS stores per-account filesystem metadata and file chunks under `/var/lib/v-sftp/filesystems`. Both storage roots are provisioned with mode `0700`; the package post-install hook enforces these modes on fresh installation and upgrade. systemd keeps the parent state and log directories at mode `0750`. The SSH host key is under `/var/lib/v-sftp`, and logs are under `/var/log/v-sftp`. The package includes legacy account/filesystem import utilities for development and recovery tooling only; they are not part of the production installation path. Production uses clean account and CompactFS stores. The daemon has no SQL account backend. Package removal stops the service but preserves configuration and data. The Debian package acceptance workflow exercises a higher-version upgrade, removal, and reinstall against sentinel account-store, filesystem-store, host-key, and configuration files; every sentinel must survive each transition.

The systemd unit uses a 45-second stop timeout. Container supervisors must grant at least 45 seconds for shutdown as well; with Docker, use `docker stop --time 45 <container>`. v-sftp withdraws readiness, stops accepting new SSH sessions, allows a 20-second graceful drain, then closes remaining transports and waits for handler exit before closing storage.

## Linux archive

The tar archive contains the v-sftp server, optional legacy-data utilities, and documentation, but not Couchbase Lite's shared library. Install the Couchbase Lite C 4.1.3 runtime as shown above and ensure the dynamic linker can resolve `libcblite` before running the binary. The archive is built for Linux amd64 only.

## Nix

The flake currently provides a development shell only. It does not provide a distributable package or NixOS module: those require a reproducible derivation for the Couchbase Lite C native runtime and its shared-library closure. Do not use the previous package/module outputs as a supported installation route.

## Manual pages

- `man v-sftp` documents the server and configuration.
- `man v-sftp-mount-fuse` documents the Linux CompactFS-backed FUSE mount. `mount-couchbase-fuse` remains a compatibility alias.
- `man v-sftp-migrate-accounts` documents the one-time legacy account importer.
- `man v-sftp-migrate-filesystem` documents optional non-production legacy-data tooling.

A local `.env` file is optional. Process environment variables override values loaded from `.env`; this permits systemd and containers to configure v-sftp without relying on a working-directory file.

# Packaging, Nix and releases

## Release artifacts

A version tag (vX.Y.Z) starts the Release packages workflow. GoReleaser builds the supported Linux amd64 archive and Debian/RPM packages
with CGo enabled and the pinned Couchbase Lite C native dependency installed.
The current release target is intentionally Linux amd64; macOS, Windows and
other architectures are not release targets until their native Couchbase Lite
runtime and packaging are validated. SHA-256 checksums are generated. Linux
packages include the systemd unit, an example environment file, and both
manual pages.

Create a release from a verified commit:

```sh
git tag -s vX.Y.Z -m "v-sftp vX.Y.Z"
git push origin vX.Y.Z
```

## Debian and RPM

Install the package with the system package manager. It installs
/usr/bin/v-sftp, /etc/v-sftp/v-sftp.env, a systemd unit and the manual pages.
Review the environment file, then run:

```sh
sudo systemctl enable --now v-sftp
sudo systemctl status v-sftp
```

The service stores filesystem documents and file blobs in Couchbase Lite under
/var/lib/v-sftp/storage, account records in SQLite at
/var/lib/v-sftp/sftp.db, the SSH host key under /var/lib/v-sftp, and logs under
/var/log/v-sftp. Change the environment file
before exposing the service. Package removal stops the service but preserves
configuration and data.

## Nix

The flake exposes a package, app, development shell and NixOS module:

```sh
nix build .#v-sftp
nix run .
nix develop
```

NixOS module:

```nix
{
  imports = [ inputs.v-sftp.nixosModules.default ];
  services.v-sftp = {
    enable = true;
    listenAddress = "0.0.0.0:2022";
    # environmentFile = "/run/secrets/v-sftp.env";
  };
}
```

The module runs under a dedicated system user and provisions persistent state
and log directories. Supply secrets through a root-managed EnvironmentFile;
do not put database credentials in the Nix store.

## Manual pages

man v-sftp documents the server and configuration. man v-sftp-mount-couchbase-fuse.1
documents the Linux Couchbase Lite-backed FUSE mount. Both are shipped in release
archives and native Linux packages.

A local .env file is optional. Process environment variables override values
loaded from .env; this permits systemd and NixOS services to configure v-sftp
without relying on a working-directory file.

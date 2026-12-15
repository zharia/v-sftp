# Packaging, Nix and releases

## Download a compiled release

The [GitHub Releases page](https://github.com/zharia/v-sftp/releases/latest) contains ready-to-run v-sftp binaries and Linux packages. You do not need Go installed to run a downloaded binary.

To create a release from the current `main` branch:

1. Open [Actions → Release packages](https://github.com/zharia/v-sftp/actions/workflows/release.yml).
2. Select **Run workflow**.
3. Leave the source ref as `main`.
4. Leave the version blank for an automatically numbered prerelease, or enter a version such as `1.0.0`.
5. Run the workflow. Once its checks and compilation finish, open the published release from the [Releases page](https://github.com/zharia/v-sftp/releases).

The automatically numbered build is published as a prerelease (for example, `v0.0.0-main.123`). A supplied stable version such as `1.0.0` creates `v1.0.0`. You can also publish by pushing a version tag:

```sh
git tag -s v1.0.0 -m "v-sftp v1.0.0"
git push origin v1.0.0
```

Each release includes:
- Linux `amd64` and `arm64` tarballs, plus Debian `.deb` and RPM `.rpm` packages.
- macOS `amd64` and `arm64` tarballs.
- Windows `amd64` zip archive.
- SHA-256 checksums in `checksums.txt`.

### Run the Linux binary

For a typical x86-64 Linux machine (including CachyOS), download the asset named `v-sftp_<version>_linux_amd64.tar.gz` from the release page, then:

```sh
tar -xzf v-sftp_*_linux_amd64.tar.gz
chmod +x v-sftp
./v-sftp
```

The archive includes the README, license, manual pages and example environment file. Copy `packaging/v-sftp.env.example` to `.env` if you want to configure the service with a file; otherwise configure it with environment variables. The server creates its configured data directories and SSH host key on first run. Review the configuration and network exposure before running it as a publicly accessible service.

To verify an archive against the published checksum file, download `checksums.txt` and run:

```sh
sha256sum -c checksums.txt
```

The Linux packages install the binary, systemd unit, example environment file and manual pages. See the package installation notes below.

## Debian and RPM

Install the package with the system package manager. It installs
/usr/bin/v-sftp, /etc/v-sftp/v-sftp.env, a systemd unit and the manual pages.
Review the environment file, then run:

```sh
sudo systemctl enable --now v-sftp
sudo systemctl status v-sftp
```

The service defaults to filesystem storage under /var/lib/v-sftp/files, a
SQLite database at /var/lib/v-sftp/sftp.db, a persistent host key under
/var/lib/v-sftp, and logs under /var/log/v-sftp. Change the environment file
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

man v-sftp documents the server and configuration. man v-sftp-mount-db-fuse
documents the Linux database-backed FUSE mount. Both are shipped in release
archives and native Linux packages.

A local .env file is optional. Process environment variables override values
loaded from .env; this permits systemd and NixOS services to configure v-sftp
without relying on a working-directory file.

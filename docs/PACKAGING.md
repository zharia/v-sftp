# Standalone binaries and releases

## What a release contains

Every platform release asset is the **v-sftp executable itself**. There are no tarballs, zip files, Debian packages, RPMs, or installer wrappers.

The executable contains the Go application and its compiled dependencies. The read-only web portal's HTML, CSS, and JavaScript are embedded into the executable at build time. The SQLite implementation is pure Go and is statically included. The build sets `CGO_ENABLED=0`, so the executable does not depend on a separately installed Go runtime or C runtime.

One executable is produced for each supported operating-system/CPU combination:

| Asset suffix | Target |
|---|---|
| `linux_amd64` | Linux x86-64 |
| `linux_arm64` | Linux ARM64 |
| `darwin_amd64` | macOS Intel |
| `darwin_arm64` | macOS Apple Silicon |
| `windows_amd64.exe` | Windows x86-64 |

The release also contains `checksums.txt`; it is a verification file, not an application dependency.

## Download and run on Linux

For a typical x86-64 Linux system:

1. Open the [latest v-sftp release](https://github.com/zharia/v-sftp/releases/latest).
2. Download the asset ending in `linux_amd64` (the asset is a single executable).
3. Run:

```sh
chmod +x v-sftp_*_linux_amd64
./v-sftp_*_linux_amd64 serve
```

No extraction, package manager, Go installation, or companion application files are required.

The `serve` command starts the SFTP daemon, health endpoints, local administration socket, and read-only web portal in the foreground. Stop it with Ctrl+C. The server creates its configured data directories and SSH host key on first run. Configure it with process environment variables or place an optional `.env` file in the working directory. See the configuration reference in the README before exposing the service to a network.

## Runtime requirements and boundaries

The application code and web portal are in the binary, but a standalone executable cannot eliminate infrastructure that is inherently external:

- **SQLite mode:** the database engine is embedded; the database file is created on the host.
- **PostgreSQL mode:** requires a reachable PostgreSQL server.
- **Database FUSE mount:** Linux only; requires kernel FUSE support and access to `/dev/fuse`.
- **Filesystem storage:** requires writable host directories for the configured files, logs, and SSH host key.

These are runtime resources, not additional v-sftp executables or libraries.

## Verify the download

Download `checksums.txt` from the same release and verify the executable from the directory containing both files:

```sh
sha256sum -c checksums.txt
```

## Create a release

To build from the current `main` branch:

1. Open [Actions → Release packages](https://github.com/zharia/v-sftp/actions/workflows/release.yml).
2. Select **Run workflow**.
3. Leave the source ref as `main`.
4. Leave the version blank for an automatically numbered prerelease, or enter a semantic version such as `1.0.0`.
5. Run the workflow. The published standalone executables appear on the [GitHub Releases page](https://github.com/zharia/v-sftp/releases).

A pushed version tag also triggers a release:

```sh
git tag -s v1.0.0 -m "v-sftp v1.0.0"
git push origin v1.0.0
```

#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

DATA_DIR=${V_SFTP_DATA_DIR:-/var/lib/v-sftp}
STORAGE_DB_DIR=${STORAGE_DB_DIR:-$DATA_DIR/storage}
FILESYSTEM_STORAGE_DIR=${FILESYSTEM_STORAGE_DIR:-$DATA_DIR/filesystems}
ARCHIVE=${1:-}
BACKUP_RECIPIENT=${V_SFTP_BACKUP_RECIPIENT:-}
REQUIRE_ENCRYPTION=${V_SFTP_BACKUP_REQUIRE_ENCRYPTION:-0}

if [[ -z "$ARCHIVE" ]]; then
  echo "usage: v-sftp-backup.sh /secure/backup/path/v-sftp-<timestamp>.tar.gz[.age]" >&2
  exit 2
fi
if [[ $EUID -ne 0 ]]; then
  echo "backup must run as root to preserve database and host-key ownership" >&2
  exit 1
fi
for command in flock tar sha256sum realpath stat chown; do
  command -v "$command" >/dev/null || { echo "required command not found: $command" >&2; exit 1; }
done

[[ -d "$DATA_DIR" && ! -L "$DATA_DIR" ]] || { echo "data directory must be an existing real directory: $DATA_DIR" >&2; exit 1; }
DATA_DIR=$(realpath -e "$DATA_DIR")
DATA_MODE=$(stat -c '%a' "$DATA_DIR")
if (( (8#$DATA_MODE & 0022) != 0 )); then
  echo "data directory must not be group- or world-writable: $DATA_DIR (mode $DATA_MODE)" >&2
  exit 1
fi
STORAGE_DB_DIR=$(realpath -m "$STORAGE_DB_DIR")
FILESYSTEM_STORAGE_DIR=$(realpath -m "$FILESYSTEM_STORAGE_DIR")
case "$STORAGE_DB_DIR/" in "$DATA_DIR/"*) ;; *) echo "Couchbase Lite directory must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
case "$FILESYSTEM_STORAGE_DIR/" in "$DATA_DIR/"*) ;; *) echo "CompactFS directory must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
[[ -d "$FILESYSTEM_STORAGE_DIR" ]] || { echo "CompactFS directory does not exist: $FILESYSTEM_STORAGE_DIR" >&2; exit 1; }
DB_NAME=${STORAGE_DB_NAME:-v-sftp}
[[ -d "$STORAGE_DB_DIR/$DB_NAME.cblite2" ]] || { echo "Couchbase Lite database does not exist: $STORAGE_DB_DIR/$DB_NAME.cblite2" >&2; exit 1; }

HOST_KEY_PATH=$(realpath -m "${HOST_KEY_PATH:-$DATA_DIR/host_key}")
case "$HOST_KEY_PATH" in "$DATA_DIR"/*) ;; *) echo "HOST_KEY_PATH must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
[[ -s "$HOST_KEY_PATH" ]] || { echo "SSH host key does not exist: $HOST_KEY_PATH" >&2; exit 1; }
[[ "$(stat -c '%a' "$STORAGE_DB_DIR")" == "700" ]] || { echo "Couchbase Lite directory must have mode 0700: $STORAGE_DB_DIR" >&2; exit 1; }
[[ "$(stat -c '%a' "$FILESYSTEM_STORAGE_DIR")" == "700" ]] || { echo "CompactFS directory must have mode 0700: $FILESYSTEM_STORAGE_DIR" >&2; exit 1; }
[[ "$(stat -c '%a' "$HOST_KEY_PATH")" == "600" ]] || { echo "SSH host key must have mode 0600: $HOST_KEY_PATH" >&2; exit 1; }


if [[ "$REQUIRE_ENCRYPTION" != "0" && "$REQUIRE_ENCRYPTION" != "1" ]]; then
  echo "V_SFTP_BACKUP_REQUIRE_ENCRYPTION must be 0 or 1" >&2
  exit 2
fi
if [[ "$REQUIRE_ENCRYPTION" == "1" && -z "$BACKUP_RECIPIENT" ]]; then
  echo "V_SFTP_BACKUP_RECIPIENT is required when encryption is mandatory" >&2
  exit 1
fi
if [[ -n "$BACKUP_RECIPIENT" ]]; then
  command -v age >/dev/null || { echo "age is required when V_SFTP_BACKUP_RECIPIENT is configured" >&2; exit 1; }
  [[ "$ARCHIVE" == *.age ]] || { echo "encrypted backup destination must end in .age" >&2; exit 2; }
fi
ARCHIVE_PARENT=$(dirname "$ARCHIVE")
mkdir -p "$ARCHIVE_PARENT"
ARCHIVE_PARENT=$(realpath -e "$ARCHIVE_PARENT")
ARCHIVE_PARENT_MODE=$(stat -c '%a' "$ARCHIVE_PARENT")
if (( (8#$ARCHIVE_PARENT_MODE & 0022) != 0 )); then
  echo "archive directory must not be group- or world-writable: $ARCHIVE_PARENT (mode $ARCHIVE_PARENT_MODE)" >&2
  exit 1
fi
ARCHIVE="$ARCHIVE_PARENT/$(basename "$ARCHIVE")"
case "$ARCHIVE/" in "$DATA_DIR/"*) echo "backup archive must be outside the live data directory" >&2; exit 1;; esac
LOCK_FILE="$STORAGE_DB_DIR/.v-sftp-process.lock"
if [[ -e "$LOCK_FILE" || -L "$LOCK_FILE" ]]; then
  [[ -f "$LOCK_FILE" && ! -L "$LOCK_FILE" ]] || {
    echo "storage process lock must be a regular, non-symlink file: $LOCK_FILE" >&2
    exit 1
  }
fi
exec 9>>"$LOCK_FILE"
# Validate the opened inode, not merely the pathname. This detects a symlink
# or hard-link substitution between the pre-open check and shell redirection.
LOCK_FD_INFO=$(stat -Lc '%F|%h|%a|%d:%i' "/proc/self/fd/9")
LOCK_PATH_INFO=$(stat -c '%F|%h|%a|%d:%i' "$LOCK_FILE")
if [[ "$LOCK_FD_INFO" != "$LOCK_PATH_INFO" || ( "$LOCK_FD_INFO" != "regular file|1|600|"* && "$LOCK_FD_INFO" != "regular empty file|1|600|"* ) ]]; then
  echo "storage process lock is not a private, single-link regular file: $LOCK_FILE" >&2
  exit 1
fi
if ! flock -n 9; then
  echo "v-sftp or a FUSE mount currently owns the Couchbase Lite directory; stop it before backup" >&2
  exit 1
fi
# A lock file created by this root-run utility must remain accessible to the
# service account on its next startup.
chown --reference="$STORAGE_DB_DIR" /proc/self/fd/9

tmp=$(mktemp "$ARCHIVE.tmp.XXXXXX")
sum_tmp=$(mktemp "$ARCHIVE.sha256.tmp.XXXXXX")
listing_tmp=$(mktemp "$ARCHIVE.listing.tmp.XXXXXX")
encrypted_tmp=""
cleanup() { rm -f "$tmp" "$sum_tmp" "$listing_tmp" ${encrypted_tmp:+"$encrypted_tmp"}; }
trap cleanup EXIT

# The archive contains the Couchbase Lite account database, every CompactFS
# account volume, and the SSH host key. The process lock fences active daemon
# and legacy FUSE owners for the entire cold archive operation.
tar --create --gzip --file="$tmp" --directory="$DATA_DIR" --numeric-owner --acls --xattrs .
tar --list --gzip --file="$tmp" >/dev/null

# The restore contract intentionally accepts regular files and directories
# only. Reject links and special nodes here, rather than creating an archive
# that this product's own restore utility will refuse to install.
if ! tar --list --verbose --quoting-style=escape --gzip --file="$tmp" > "$listing_tmp"; then
  echo "could not validate the completed backup archive; backup aborted" >&2
  exit 1
fi
if awk '
  substr($0, 1, 1) != "-" && substr($0, 1, 1) != "d" { bad=1 }
  END { exit bad ? 0 : 1 }
' "$listing_tmp"; then
  echo "data directory contains a symlink, hard link or unsupported special file; backup aborted" >&2
  exit 1
fi
if [[ -n "$BACKUP_RECIPIENT" ]]; then
  encrypted_tmp=$(mktemp "$ARCHIVE.encrypted.tmp.XXXXXX")
  age --encrypt --recipient "$BACKUP_RECIPIENT" --output "$encrypted_tmp" "$tmp"
  chmod 0600 "$encrypted_tmp"
  mv -f "$encrypted_tmp" "$ARCHIVE"
  encrypted_tmp=""
else
  mv -f "$tmp" "$ARCHIVE"
fi
(
  cd "$ARCHIVE_PARENT"
  sha256sum "$(basename "$ARCHIVE")"
) > "$sum_tmp"
mv -f "$sum_tmp" "$ARCHIVE.sha256"
trap - EXIT
echo "Backup created: $ARCHIVE"
echo "Checksum: $ARCHIVE.sha256"
if [[ -n "$BACKUP_RECIPIENT" ]]; then echo "Encryption: age (recipient $BACKUP_RECIPIENT)"; else echo "Encryption: none (configure V_SFTP_BACKUP_RECIPIENT for age encryption)"; fi

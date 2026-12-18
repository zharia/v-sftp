#!/usr/bin/env bash
set -Eeuo pipefail
umask 077

DATA_DIR=${V_SFTP_DATA_DIR:-/var/lib/v-sftp}
STORAGE_DB_DIR=${STORAGE_DB_DIR:-$DATA_DIR/storage}
FILESYSTEM_STORAGE_DIR=${FILESYSTEM_STORAGE_DIR:-$DATA_DIR/filesystems}
ARCHIVE=${1:-}

if [[ -z "$ARCHIVE" ]]; then
  echo "usage: v-sftp-restore.sh /secure/backup/path/v-sftp-<timestamp>.tar.gz" >&2
  exit 2
fi
if [[ $EUID -ne 0 ]]; then
  echo "restore must run as root to preserve database and host-key ownership" >&2
  exit 1
fi
for command in flock tar sha256sum realpath stat chown; do
  command -v "$command" >/dev/null || { echo "required command not found: $command" >&2; exit 1; }
done
[[ -f "$ARCHIVE" && ! -L "$ARCHIVE" && -f "$ARCHIVE.sha256" && ! -L "$ARCHIVE.sha256" ]] || { echo "archive and checksum sidecar must both be regular, non-symlink files" >&2; exit 1; }
ARCHIVE_PARENT=$(realpath -e "$(dirname "$ARCHIVE")")
ARCHIVE="$ARCHIVE_PARENT/$(basename "$ARCHIVE")"
ARCHIVE_PARENT_MODE=$(stat -c '%a' "$ARCHIVE_PARENT")
if (( (8#$ARCHIVE_PARENT_MODE & 0022) != 0 )); then
  echo "archive directory must not be group- or world-writable: $ARCHIVE_PARENT (mode $ARCHIVE_PARENT_MODE)" >&2
  exit 1
fi
[[ -f "$ARCHIVE" && ! -L "$ARCHIVE" && -f "$ARCHIVE.sha256" && ! -L "$ARCHIVE.sha256" ]] || { echo "archive or checksum sidecar changed during path validation" >&2; exit 1; }
(cd "$ARCHIVE_PARENT" && sha256sum --check "$(basename "$ARCHIVE").sha256")

[[ -d "$DATA_DIR" && ! -L "$DATA_DIR" ]] || { echo "data directory must be an existing real directory: $DATA_DIR" >&2; exit 1; }
DATA_DIR=$(realpath -e "$DATA_DIR")
DATA_MODE=$(stat -c '%a' "$DATA_DIR")
if (( (8#$DATA_MODE & 0022) != 0 )); then
  echo "data directory must not be group- or world-writable: $DATA_DIR (mode $DATA_MODE)" >&2
  exit 1
fi
DATA_PARENT=$(dirname "$DATA_DIR")
DATA_PARENT=$(realpath -e "$DATA_PARENT")
STORAGE_DB_DIR=$(realpath -m "$STORAGE_DB_DIR")
FILESYSTEM_STORAGE_DIR=$(realpath -m "$FILESYSTEM_STORAGE_DIR")
case "$STORAGE_DB_DIR/" in "$DATA_DIR/"*) ;; *) echo "STORAGE_DB_DIR must be inside V_SFTP_DATA_DIR" >&2; exit 1;; esac
case "$FILESYSTEM_STORAGE_DIR/" in "$DATA_DIR/"*) ;; *) echo "FILESYSTEM_STORAGE_DIR must be inside V_SFTP_DATA_DIR" >&2; exit 1;; esac
STORAGE_REL=${STORAGE_DB_DIR#"$DATA_DIR"/}
FILESYSTEM_REL=${FILESYSTEM_STORAGE_DIR#"$DATA_DIR"/}
HOST_KEY_PATH=$(realpath -m "${HOST_KEY_PATH:-$DATA_DIR/host_key}")
case "$HOST_KEY_PATH" in "$DATA_DIR"/*) ;; *) echo "HOST_KEY_PATH must be inside V_SFTP_DATA_DIR" >&2; exit 1;; esac
HOST_KEY_REL=${HOST_KEY_PATH#"$DATA_DIR"/}

# Refuse to restore over a live service. systemd is stopped before the process
# lock is acquired; non-systemd/container operators must stop all owners first.
systemd_was_active=false
if command -v systemctl >/dev/null && systemctl is-active --quiet v-sftp.service; then
  systemd_was_active=true
  systemctl stop v-sftp.service
fi
mkdir -p "$STORAGE_DB_DIR"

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
  echo "v-sftp or a FUSE mount still owns the Couchbase Lite directory; restore aborted" >&2
  exit 1
fi
chown --reference="$STORAGE_DB_DIR" /proc/self/fd/9

# Reject path traversal and absolute paths before extraction.
if tar --list --quoting-style=escape --gzip --file="$ARCHIVE" | awk '
  /^\// { bad=1 }
  /(^|\/)\.\.(\/|$)/ { bad=1 }
  END { exit bad ? 0 : 1 }
'; then
  echo "backup contains an unsafe archive path" >&2
  exit 1
fi

# The persisted data layout requires regular files and directories only.
# Reject links and special nodes before extraction to prevent path redirection.
if tar --list --verbose --quoting-style=escape --gzip --file="$ARCHIVE" | awk '
  substr($0, 1, 1) != "-" && substr($0, 1, 1) != "d" { bad=1 }
  END { exit bad ? 0 : 1 }
'; then
  echo "backup contains unsupported link or special-file entries" >&2
  exit 1
fi

stage=$(mktemp -d "$DATA_PARENT/.v-sftp-restore.XXXXXX")
old="$DATA_DIR.pre-restore.$(date -u +%Y%m%dT%H%M%SZ)-$$"
[[ ! -e "$old" ]] || { echo "rollback path already exists: $old" >&2; exit 1; }
restore_in_progress=false
cleanup() {
  local status=$?
  # The live tree is moved aside immediately before the staged tree is
  # installed. If the shell is interrupted in that narrow interval, put the
  # original tree back before cleaning the staging directory.
  if [[ "$restore_in_progress" == true && -d "$old" && ! -e "$DATA_DIR" ]]; then
    if mv "$old" "$DATA_DIR"; then
      restore_in_progress=false
      echo "restore interrupted before installation; original data directory rolled back" >&2
    else
      echo "CRITICAL: automatic restore rollback failed; original data remains at $old" >&2
    fi
  fi
  [[ -z "${stage:-}" ]] || rm -rf "$stage"
  return "$status"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

tar --extract --gzip --file="$ARCHIVE" --directory="$stage" --numeric-owner --same-owner --acls --xattrs
[[ -d "$stage/$STORAGE_REL" ]] || { echo "archive is missing Couchbase Lite account directory: $STORAGE_REL" >&2; exit 1; }
[[ -d "$stage/$FILESYSTEM_REL" ]] || { echo "archive is missing CompactFS filesystem directory: $FILESYSTEM_REL" >&2; exit 1; }
DB_NAME=${STORAGE_DB_NAME:-v-sftp}
[[ -d "$stage/$STORAGE_REL/$DB_NAME.cblite2" ]] || { echo "archive is missing Couchbase Lite database $DB_NAME.cblite2" >&2; exit 1; }
[[ -s "$stage/$HOST_KEY_REL" ]] || { echo "archive is missing the SSH host key: $HOST_KEY_REL" >&2; exit 1; }
[[ "$(stat -c '%a' "$stage/$STORAGE_REL")" == "700" ]] || { echo "archive has insecure Couchbase Lite directory permissions" >&2; exit 1; }
[[ "$(stat -c '%a' "$stage/$FILESYSTEM_REL")" == "700" ]] || { echo "archive has insecure CompactFS directory permissions" >&2; exit 1; }
[[ "$(stat -c '%a' "$stage/$HOST_KEY_REL")" == "600" ]] || { echo "archive has insecure SSH host-key permissions" >&2; exit 1; }

# Lock the restored tree itself before the directory swap. The original lock
# file moves with the old tree; holding the staged inode closes the ownership
# gap after the new data directory is installed.
STAGED_LOCK_FILE="$stage/$STORAGE_REL/.v-sftp-process.lock"
if [[ -e "$STAGED_LOCK_FILE" || -L "$STAGED_LOCK_FILE" ]]; then
  [[ -f "$STAGED_LOCK_FILE" && ! -L "$STAGED_LOCK_FILE" ]] || {
    echo "staged storage process lock must be a regular, non-symlink file" >&2
    exit 1
  }
fi
exec 8>>"$STAGED_LOCK_FILE"
STAGED_FD_INFO=$(stat -Lc '%F|%h|%a|%d:%i' /proc/self/fd/8)
STAGED_PATH_INFO=$(stat -c '%F|%h|%a|%d:%i' "$STAGED_LOCK_FILE")
if [[ "$STAGED_FD_INFO" != "$STAGED_PATH_INFO" || ( "$STAGED_FD_INFO" != "regular file|1|600|"* && "$STAGED_FD_INFO" != "regular empty file|1|600|"* ) ]]; then
  echo "staged storage process lock is not a private, single-link regular file" >&2
  exit 1
fi
if ! flock -n 8; then
  echo "staged backup contains a storage lock that is unexpectedly held" >&2
  exit 1
fi
chown --reference="$stage/$STORAGE_REL" /proc/self/fd/8

# Keep the pre-restore tree for rollback; the restored tree is swapped into place.
# Set the state before the first rename so a queued signal cannot arrive in the
# interval between the rename completing and the state being recorded.
restore_in_progress=true
mv "$DATA_DIR" "$old"
if ! mv "$stage" "$DATA_DIR"; then
  if mv "$old" "$DATA_DIR"; then
    restore_in_progress=false
    echo "could not install restored data directory; original data was rolled back" >&2
  else
    echo "CRITICAL: restore installation and automatic rollback both failed; original data remains at $old" >&2
  fi
  exit 1
fi
stage=""
restore_in_progress=false
echo "Restore completed: $DATA_DIR"
echo "Previous data retained at: $old"
if [[ "$systemd_was_active" == true ]]; then echo "The service was stopped for restore and remains stopped; verify the restored data, then start it with systemctl start v-sftp.service."; else echo "Verify the restored data before starting v-sftp."; fi

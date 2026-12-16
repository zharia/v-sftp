#!/usr/bin/env bash
set -Eeuo pipefail

DATA_DIR=${V_SFTP_DATA_DIR:-/var/lib/v-sftp}
STORAGE_DB_DIR=${STORAGE_DB_DIR:-$DATA_DIR/storage}
ARCHIVE=${1:-}

if [[ -z "$ARCHIVE" ]]; then
  echo "usage: v-sftp-backup.sh /secure/backup/path/v-sftp-<timestamp>.tar.gz" >&2
  exit 2
fi
if [[ $EUID -ne 0 ]]; then
  echo "backup must run as root to preserve database and host-key ownership" >&2
  exit 1
fi
for command in flock tar sha256sum realpath; do
  command -v "$command" >/dev/null || { echo "required command not found: $command" >&2; exit 1; }
done

DATA_DIR=$(realpath -e "$DATA_DIR")
STORAGE_DB_DIR=$(realpath -m "$STORAGE_DB_DIR")
case "$STORAGE_DB_DIR/" in "$DATA_DIR/"*) ;; *) echo "Couchbase Lite directory must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
DB_NAME=${STORAGE_DB_NAME:-v-sftp}
[[ -d "$STORAGE_DB_DIR/$DB_NAME.cblite2" ]] || { echo "Couchbase Lite database does not exist: $STORAGE_DB_DIR/$DB_NAME.cblite2" >&2; exit 1; }

HOST_KEY_PATH=$(realpath -m "${HOST_KEY_PATH:-$DATA_DIR/host_key}")
case "$HOST_KEY_PATH" in "$DATA_DIR"/*) ;; *) echo "HOST_KEY_PATH must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
[[ -s "$HOST_KEY_PATH" ]] || { echo "SSH host key does not exist: $HOST_KEY_PATH" >&2; exit 1; }

DB_TYPE=${DB_TYPE:-sqlite}
case "$DB_TYPE" in
  sqlite)
    ACCOUNT_DB_PATH=${DB_DSN:-$DATA_DIR/sftp.db}
    ACCOUNT_DB_PATH=${ACCOUNT_DB_PATH#file:}
    [[ "$ACCOUNT_DB_PATH" != *\?* ]] || { echo "SQLite URI options are not supported by the backup script; configure a plain database path" >&2; exit 1; }
    ACCOUNT_DB_PATH=$(realpath -m "$ACCOUNT_DB_PATH")
    case "$ACCOUNT_DB_PATH" in "$DATA_DIR"/*) ;; *) echo "SQLite DB_DSN must be inside V_SFTP_DATA_DIR for a complete backup" >&2; exit 1;; esac
    [[ -f "$ACCOUNT_DB_PATH" ]] || { echo "SQLite account database does not exist: $ACCOUNT_DB_PATH" >&2; exit 1; }
    ;;
  postgres) ;;
  *) echo "unsupported DB_TYPE for backup: $DB_TYPE" >&2; exit 1;;
esac

ARCHIVE_PARENT=$(dirname "$ARCHIVE")
mkdir -p "$ARCHIVE_PARENT"
ARCHIVE_PARENT=$(realpath -e "$ARCHIVE_PARENT")
ARCHIVE="$ARCHIVE_PARENT/$(basename "$ARCHIVE")"
case "$ARCHIVE/" in "$DATA_DIR/"*) echo "backup archive must be outside the live data directory" >&2; exit 1;; esac
[[ -d "$STORAGE_DB_DIR" ]] || { echo "Couchbase Lite directory does not exist: $STORAGE_DB_DIR" >&2; exit 1; }
DB_NAME=${STORAGE_DB_NAME:-v-sftp}
[[ -d "$STORAGE_DB_DIR/$DB_NAME.cblite2" ]] || { echo "Couchbase Lite database does not exist: $STORAGE_DB_DIR/$DB_NAME.cblite2" >&2; exit 1; }
HOST_KEY_PATH=${HOST_KEY_PATH:-$DATA_DIR/host_key}
[[ -s "$HOST_KEY_PATH" ]] || { echo "SSH host key does not exist: $HOST_KEY_PATH" >&2; exit 1; }

LOCK_FILE="$STORAGE_DB_DIR/.v-sftp-process.lock"
exec 9>"$LOCK_FILE"
if ! flock -n 9; then
  echo "v-sftp or a FUSE mount currently owns the Couchbase Lite directory; stop it before backup" >&2
  exit 1
fi

tmp=$(mktemp "$ARCHIVE.tmp.XXXXXX")
sum_tmp=$(mktemp "$ARCHIVE.sha256.tmp.XXXXXX")
cleanup() { rm -f "$tmp" "$sum_tmp"; }
trap cleanup EXIT

# Couchbase Lite C requires a cold copy of the complete .cblite2 directory.
# The process lock fences server and FUSE owners for the entire archive operation.
tar --create --gzip --file="$tmp" --directory="$DATA_DIR" --numeric-owner --acls --xattrs .
tar --list --gzip --file="$tmp" >/dev/null
mv -f "$tmp" "$ARCHIVE"
(
  cd "$ARCHIVE_PARENT"
  sha256sum "$(basename "$ARCHIVE")"
) > "$sum_tmp"
mv -f "$sum_tmp" "$ARCHIVE.sha256"
trap - EXIT
echo "Backup created: $ARCHIVE"
echo "Checksum: $ARCHIVE.sha256"

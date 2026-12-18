#!/usr/bin/env bash
set -Eeuo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
WORK=$(mktemp -d)
trap 'sudo rm -rf "$WORK"' EXIT
DATA="$WORK/data"
mkdir -p "$DATA/storage/v-sftp.cblite2" "$DATA/filesystems"
chmod 0700 "$DATA" "$DATA/storage" "$DATA/storage/v-sftp.cblite2" "$DATA/filesystems"
printf 'test host identity\n' > "$DATA/host_key"
chmod 0600 "$DATA/host_key"
printf 'account fixture\n' > "$DATA/storage/v-sftp.cblite2/account.db"
printf 'filesystem fixture\n' > "$DATA/filesystems/volume"
chmod 0600 "$DATA/storage/v-sftp.cblite2/account.db" "$DATA/filesystems/volume"

age-keygen -o "$WORK/identity" 2>"$WORK/keygen.log"
chmod 0600 "$WORK/identity"
RECIPIENT=$(age-keygen -y "$WORK/identity")
ARCHIVE="$WORK/v-sftp-test.tar.gz.age"

sudo env \
  V_SFTP_DATA_DIR="$DATA" \
  STORAGE_DB_DIR="$DATA/storage" \
  STORAGE_DB_NAME=v-sftp \
  FILESYSTEM_STORAGE_DIR="$DATA/filesystems" \
  HOST_KEY_PATH="$DATA/host_key" \
  V_SFTP_BACKUP_RECIPIENT="$RECIPIENT" \
  V_SFTP_BACKUP_REQUIRE_ENCRYPTION=1 \
  bash "$ROOT/scripts/v-sftp-backup.sh" "$ARCHIVE"

test -s "$ARCHIVE"
test -s "$ARCHIVE.sha256"
(cd "$WORK" && sudo sha256sum --check "$ARCHIVE.sha256")
sudo age --decrypt --identity "$WORK/identity" --output "$WORK/decrypted.tar.gz" "$ARCHIVE"
sudo tar --list --gzip --file="$WORK/decrypted.tar.gz" >/dev/null

RESTORE_DATA="$WORK/restored-data"
mkdir -m 0700 "$RESTORE_DATA"
sudo sha256sum "$WORK/decrypted.tar.gz" | sudo tee "$WORK/decrypted.tar.gz.sha256" >/dev/null
sudo env \
  V_SFTP_DATA_DIR="$RESTORE_DATA" \
  STORAGE_DB_DIR="$RESTORE_DATA/storage" \
  STORAGE_DB_NAME=v-sftp \
  FILESYSTEM_STORAGE_DIR="$RESTORE_DATA/filesystems" \
  HOST_KEY_PATH="$RESTORE_DATA/host_key" \
  bash "$ROOT/scripts/v-sftp-restore.sh" "$WORK/decrypted.tar.gz"
test "$(sudo cat "$RESTORE_DATA/storage/v-sftp.cblite2/account.db")" = "account fixture"
test "$(sudo cat "$RESTORE_DATA/filesystems/volume")" = "filesystem fixture"

if [[ -e "$WORK/v-sftp-test.tar.gz" ]]; then
  echo "plaintext archive unexpectedly published" >&2
  exit 1
fi

if sudo env \
  V_SFTP_DATA_DIR="$DATA" \
  STORAGE_DB_DIR="$DATA/storage" \
  STORAGE_DB_NAME=v-sftp \
  FILESYSTEM_STORAGE_DIR="$DATA/filesystems" \
  HOST_KEY_PATH="$DATA/host_key" \
  V_SFTP_BACKUP_REQUIRE_ENCRYPTION=1 \
  bash "$ROOT/scripts/v-sftp-backup.sh" "$WORK/no-recipient.tar.gz.age"; then
  echo "mandatory encryption accepted a missing recipient" >&2
  exit 1
fi

echo "Encrypted backup acceptance passed"

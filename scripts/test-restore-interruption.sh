#!/usr/bin/env bash
set -Eeuo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
WORK=$(mktemp -d)
chmod 0700 "$WORK"
trap 'sudo rm -rf "$WORK"' EXIT

DATA="$WORK/data"
SOURCE="$WORK/archive-source"
ARCHIVE_DIR="$WORK/archives"
HOOKS="$WORK/hooks"
mkdir -p "$SOURCE/storage/v-sftp.cblite2" "$SOURCE/filesystems" "$ARCHIVE_DIR" "$HOOKS"
chmod 0700 "$SOURCE" "$SOURCE/storage" "$SOURCE/storage/v-sftp.cblite2" "$SOURCE/filesystems" "$ARCHIVE_DIR" "$HOOKS"
printf 'restored account fixture\n' > "$SOURCE/storage/v-sftp.cblite2/account.db"
printf 'restored filesystem fixture\n' > "$SOURCE/filesystems/restored.marker"
printf 'restored host identity\n' > "$SOURCE/host_key"
chmod 0600 "$SOURCE/storage/v-sftp.cblite2/account.db" "$SOURCE/filesystems/restored.marker" "$SOURCE/host_key"
sudo mkdir -p "$DATA/storage/v-sftp.cblite2" "$DATA/filesystems"
sudo chmod 0700 "$DATA" "$DATA/storage" "$DATA/storage/v-sftp.cblite2" "$DATA/filesystems"
printf 'original live data\n' | sudo tee "$DATA/original.marker" >/dev/null
printf 'original host identity\n' | sudo tee "$DATA/host_key" >/dev/null
sudo chmod 0600 "$DATA/original.marker" "$DATA/host_key"

sudo tar -czf "$ARCHIVE_DIR/restore-interruption.tar.gz" -C "$SOURCE" .
sudo chown -R root:root "$ARCHIVE_DIR"
sudo chmod 0700 "$ARCHIVE_DIR"

cat > "$HOOKS/mv" <<'MV'
#!/usr/bin/env bash
set -Eeuo pipefail
if [[ "${1:-}" == "$RESTORE_TEST_DATA_DIR" && "${2:-}" == "$RESTORE_TEST_DATA_DIR".pre-restore.* && ! -e "$RESTORE_TEST_MARKER" ]]; then
  /usr/bin/mv "$@"
  : > "$RESTORE_TEST_MARKER"
  kill -TERM "$PPID"
  exit 0
fi
exec /usr/bin/mv "$@"
MV
chmod 0755 "$HOOKS/mv"

sudo bash -c 'cd "$1" && sha256sum restore-interruption.tar.gz > restore-interruption.tar.gz.sha256' _ "$ARCHIVE_DIR"

set +e
sudo env \
  PATH="$HOOKS:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" \
  RESTORE_TEST_DATA_DIR="$DATA" \
  RESTORE_TEST_MARKER="$WORK/term-injected" \
  V_SFTP_DATA_DIR="$DATA" \
  STORAGE_DB_DIR="$DATA/storage" \
  STORAGE_DB_NAME=v-sftp \
  FILESYSTEM_STORAGE_DIR="$DATA/filesystems" \
  HOST_KEY_PATH="$DATA/host_key" \
  bash "$ROOT/scripts/v-sftp-restore.sh" "$ARCHIVE_DIR/restore-interruption.tar.gz"
status=$?
set -e

if [[ "$status" -ne 143 ]]; then
  echo "expected restore to exit on injected SIGTERM with status 143; got $status" >&2
  exit 1
fi
[[ -f "$WORK/term-injected" ]] || { echo "SIGTERM injection did not occur" >&2; exit 1; }
sudo grep -qx 'original live data' "$DATA/original.marker"
sudo grep -qx 'original host identity' "$DATA/host_key"
[[ ! -e "$DATA/filesystems/restored.marker" ]] || { echo "staged replacement was unexpectedly installed" >&2; exit 1; }
if compgen -G "$DATA.pre-restore.*" >/dev/null; then
  echo "pre-restore tree was not restored to the live path" >&2
  exit 1
fi
if compgen -G "$WORK/.v-sftp-restore.*" >/dev/null; then
  echo "staging directory was not cleaned after interruption" >&2
  exit 1
fi
echo "Interrupted restore preserved the original live tree and cleaned the staged tree."

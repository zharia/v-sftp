#!/bin/sh
set -eu
getent group v-sftp >/dev/null 2>&1 || groupadd --system v-sftp
id v-sftp >/dev/null 2>&1 || useradd --system --gid v-sftp --home-dir /var/lib/v-sftp --no-create-home --shell /usr/sbin/nologin v-sftp
for path in /var/lib/v-sftp /var/lib/v-sftp/logs /var/lib/v-sftp/storage /var/lib/v-sftp/filesystems /var/log/v-sftp; do
  if [ -L "$path" ]; then
    echo "refusing symlinked v-sftp data directory: $path" >&2
    exit 1
  fi
done
install -d -o v-sftp -g v-sftp -m 0750 /var/lib/v-sftp /var/lib/v-sftp/logs /var/log/v-sftp
install -d -o v-sftp -g v-sftp -m 0700 /var/lib/v-sftp/storage /var/lib/v-sftp/filesystems
chmod 0700 /var/lib/v-sftp/storage /var/lib/v-sftp/filesystems
LOCK_FILE=/var/lib/v-sftp/storage/.v-sftp-process.lock
if [ -e "$LOCK_FILE" ] || [ -L "$LOCK_FILE" ]; then
  [ ! -L "$LOCK_FILE" ] || { echo "refusing symlinked storage process lock: $LOCK_FILE" >&2; exit 1; }
  [ -f "$LOCK_FILE" ] || { echo "storage process lock is not a regular file: $LOCK_FILE" >&2; exit 1; }
  [ "$(stat -c '%h' "$LOCK_FILE")" = 1 ] || { echo "storage process lock has an unexpected hard-link count: $LOCK_FILE" >&2; exit 1; }
  chown v-sftp:v-sftp "$LOCK_FILE"
  chmod 0600 "$LOCK_FILE"
fi
install -d -o root -g v-sftp -m 0750 /etc/v-sftp
if [ ! -e /etc/v-sftp/v-sftp.env ]; then
  install -o root -g v-sftp -m 0640 /etc/v-sftp/v-sftp.env.example /etc/v-sftp/v-sftp.env
fi
if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload || true
  systemctl try-restart v-sftp.service >/dev/null 2>&1 || true
fi

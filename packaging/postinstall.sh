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
install -d -o root -g v-sftp -m 0750 /etc/v-sftp
if [ ! -e /etc/v-sftp/v-sftp.env ]; then
  install -o root -g v-sftp -m 0640 /etc/v-sftp/v-sftp.env.example /etc/v-sftp/v-sftp.env
fi
if command -v systemctl >/dev/null 2>&1; then
  systemctl daemon-reload || true
  systemctl try-restart v-sftp.service >/dev/null 2>&1 || true
fi

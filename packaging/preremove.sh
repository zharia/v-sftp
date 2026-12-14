#!/bin/sh
set -eu

# Debian passes "remove" on removal and "upgrade" during upgrades.
# RPM passes 0 for final removal and 1 for upgrade.
case "${1:-}" in
  remove|0)
    if command -v systemctl >/dev/null 2>&1; then
      systemctl stop v-sftp.service >/dev/null 2>&1 || true
      systemctl disable v-sftp.service >/dev/null 2>&1 || true
    fi
    ;;
esac

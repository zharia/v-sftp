#!/bin/sh
set -eu
if command -v systemctl >/dev/null 2>&1; then
  systemctl stop v-sftp.service >/dev/null 2>&1 || true
  systemctl disable v-sftp.service >/dev/null 2>&1 || true
fi

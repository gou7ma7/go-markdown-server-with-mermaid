#!/usr/bin/env bash
set -euo pipefail
test "$(id -u)" = 0
stage=$(cd -- "$(dirname -- "$0")" && pwd)
test -d /srv/nas-content
test "$(findmnt -T /srv/nas-content -n -o SOURCE)" = "$(findmnt -T / -n -o SOURCE)"
for file in reader management-users.json runtime.env nas-reader.service seed.tar.gz origin-key origin-guard.conf; do test -f "$stage/$file"; done
if [ -f /srv/nas-content/.sync-root-id ] && [ ! -f /srv/nas-content/.sync-state.json ] && [ ! -f /srv/nas-content/.sync-state.json.bak ]; then
  echo 'Existing content directory lost its state; refusing to initialize it again.' >&2
  exit 1
fi
if systemctl is-active --quiet nas-reader.service; then systemctl stop nas-reader.service; fi
id nas-reader >/dev/null 2>&1 || useradd --system --uid 1001 --home-dir /nonexistent --shell /sbin/nologin nas-reader
install -d -m 0750 -o root -g nas-reader /etc/nas-reader
install -d -m 0755 -o root -g root /opt/nas-reader
install -m 0755 -o root -g root "$stage/reader" /opt/nas-reader/reader
install -m 0640 -o root -g nas-reader "$stage/management-users.json" /etc/nas-reader/management-users.json
install -m 0600 -o root -g root "$stage/runtime.env" /etc/nas-reader/runtime.env
install -m 0640 -o root -g nas-reader "$stage/origin-key" /etc/nas-reader/origin-key
install -d -m 0755 /etc/systemd/system/nas-reader.service.d
install -m 0644 "$stage/origin-guard.conf" /etc/systemd/system/nas-reader.service.d/origin-guard.conf
fresh_volume=0
if [ ! -f /srv/nas-content/.sync-root-id ]; then
  # Initial import only; refuse to overwrite existing root-disk content.
  test -z "$(find /srv/nas-content -mindepth 1 -maxdepth 1 ! -name lost+found -print -quit)"
  tar --extract --gzip --file "$stage/seed.tar.gz" --directory /srv/nas-content --no-same-owner
  python3 - <<'PY'
from pathlib import Path
import secrets
Path('/srv/nas-content/.sync-root-id').write_text(secrets.token_hex(24))
PY
  fresh_volume=1
fi
chown -R nas-reader:nas-reader /srv/nas-content
chmod 0750 /srv/nas-content
printf '\nSYNC_STORAGE_ID=%s\n' "$(cat /srv/nas-content/.sync-root-id)" >> /etc/nas-reader/runtime.env
if [ "$fresh_volume" = 1 ]; then
  systemd-run --wait --collect --unit=nas-reader-init --property=User=nas-reader --property=Group=nas-reader --property=EnvironmentFile=/etc/nas-reader/runtime.env --setenv=SYNC_INIT_ONLY=1 /opt/nas-reader/reader
fi
install -m 0644 "$stage/nas-reader.service" /etc/systemd/system/nas-reader.service
systemctl daemon-reload
systemctl enable --now nas-reader.service
systemctl is-active nas-reader.service
echo 'Application installed; private configuration values were not printed.'

#!/usr/bin/env bash
set -euo pipefail
[[ $(id -u) == 0 ]]
stage=$(cd -- "$(dirname -- "$0")" && pwd)
for file in reader origin-key origin-guard.conf; do [[ -f "$stage/$file" ]]; done
[[ -f /srv/nas-content/.sync-root-id && -f /srv/nas-content/.sync-state.json ]]
[[ ! -e /etc/systemd/system/nas-reader.service.d/origin-guard.conf ]]
[[ ! -e /opt/nas-reader/reader.before-origin-guard ]]
install -m 0755 /opt/nas-reader/reader /opt/nas-reader/reader.before-origin-guard
rollback() {
  install -m 0755 /opt/nas-reader/reader.before-origin-guard /opt/nas-reader/reader
  rm -f -- /etc/systemd/system/nas-reader.service.d/origin-guard.conf
  systemctl daemon-reload
  systemctl restart nas-reader.service
  echo 'Origin rollout failed; previous application restored. Content was not restored or replaced.' >&2
}
trap rollback ERR
install -m 0640 -o root -g nas-reader "$stage/origin-key" /etc/nas-reader/origin-key
install -d -m 0755 /etc/systemd/system/nas-reader.service.d
install -m 0644 "$stage/origin-guard.conf" /etc/systemd/system/nas-reader.service.d/origin-guard.conf
install -m 0755 -o root -g root "$stage/reader" /opt/nas-reader/reader.new
mv -f -- /opt/nas-reader/reader.new /opt/nas-reader/reader
systemctl daemon-reload
systemctl restart nas-reader.service
systemctl is-active --quiet nas-reader.service
python3 - <<'PY'
from pathlib import Path
import json,subprocess,urllib.request,urllib.error,hashlib,stat
key=Path('/etc/nas-reader/origin-key').read_text().strip()
checks=[]
for label,headers,wanted in [('missing-key',{},403),('wrong-key',{'X-Reader-Origin-Key':'0'*64,'X-Reader-Client-IP':'198.51.100.1'},403),('valid-key-no-user',{'X-Reader-Origin-Key':key},401)]:
 req=urllib.request.Request('http://127.0.0.1/',headers=headers)
 try:
  with urllib.request.urlopen(req,timeout=5) as response:status=response.status;observed=response.headers
 except urllib.error.HTTPError as response:status=response.code;observed=response.headers
 assert status==wanted, label
 if wanted==403:assert 'X-Reader-Rate-Limit' not in observed, 'origin check must precede rate processing'
 checks.append({'check':label,'status':status})
pid=int(subprocess.check_output(['systemctl','show','nas-reader.service','-p','MainPID','--value'],text=True))
env=dict(x.split(b'=',1) for x in Path(f'/proc/{pid}/environ').read_bytes().split(b'\0') if b'=' in x)
assert env.get(b'READER_REQUIRE_ORIGIN_KEY')==b'1'
assert env.get(b'READER_ORIGIN_KEY_FILE')==b'/etc/nas-reader/origin-key'
root=Path('/srv/nas-content');before=json.loads(Path('/var/tmp/nas-origin-guard-baseline-20261203.json').read_text())
assert (root/'.sync-root-id').read_text().strip()==before['storage_id'], 'storage identity changed'
for name,digest in before['ordinary_files'].items():assert hashlib.sha256((root/name).read_bytes()).hexdigest()==digest, 'content changed during rollout; inspect before continuing'
print(json.dumps({'origin_probes':checks,'guard_enabled':True,'secret_file_mode':oct(stat.S_IMODE(Path('/etc/nas-reader/origin-key').stat().st_mode)),'storage_identity_preserved':True,'previous_documents_preserved':True,'binary_sha256':hashlib.sha256(Path('/opt/nas-reader/reader').read_bytes()).hexdigest()}))
PY
trap - ERR
echo 'Origin validation enabled in the existing Go service; no key value printed.'

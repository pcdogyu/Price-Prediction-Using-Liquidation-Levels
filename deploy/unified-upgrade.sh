#!/usr/bin/env bash
set -euo pipefail

# Root-only release procedure for the binance unified runtime. Secrets are read
# from existing systemd environment files and are never echoed or committed.
# Verify the archive built on the publishing machine before syncing source
# or replacing either service executable.
app_root=/opt/Price-Prediction-Using-Liquidation-Levels
if [[ $# -ge 3 && -n "${3:-}" ]]; then
  app_root="$3"
fi
source_root="$app_root/source"
data_root=/var/lib/liquidation-predictor
legacy_root=/opt/tv_okx_bot
legacy_state=/var/lib/tv-okx-bot
revision="${1:?usage: unified-upgrade.sh REVISION BRANCH APP_ROOT ARCHIVE ARCHIVE_SHA256}"
build_branch="${2:?build branch required}"
incoming_package="${4:?release archive required}"
package_sha256="${5:?release archive SHA-256 required}"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
short_revision="${revision:0:12}"
backup="$data_root/backups/$stamp-$short_revision"
release_package="$data_root/builds/liquidation-predictor-$revision-linux.tar.gz"
backup_retention_days=7
backup_retention_minutes=$((backup_retention_days * 24 * 60))
binary="$app_root/liquidation-predictor"
new_binary="$app_root/liquidation-predictor.new"
collector_binary="$app_root/market-collector"
new_collector_binary="$app_root/market-collector.new"

[[ "$revision" =~ ^[0-9a-f]{40}$ ]]
[[ "$build_branch" =~ ^[A-Za-z0-9][A-Za-z0-9._/-]*$ ]]
[[ "$package_sha256" =~ ^[0-9a-f]{64}$ ]]
test -d "$source_root/.git"
test -f "$data_root/liquidation.db"
case "$(uname -m)" in
  x86_64) go_arch=amd64 ;;
  aarch64|arm64) go_arch=arm64 ;;
  *) echo "unsupported remote architecture: $(uname -m)" >&2; exit 1 ;;
esac

builder=liquidation
install -d -o "$builder" -g "$builder" -m 0750 "$data_root/builds"
exec 9>"$data_root/builds/.publish.lock"
flock -n 9 || { echo "another release is in progress" >&2; exit 1; }
build_stage="$(mktemp -d "$data_root/builds/$revision.XXXXXXXXXX")"
trap 'rm -rf -- "$build_stage" "$new_binary" "$new_collector_binary"' EXIT

# Read only the named regular files, without applying paths, modes or links from
# the archive. Check the archive checksum, manifest and native executable format.
test "$(sha256sum -- "$incoming_package" | cut -d' ' -f1)" = "$package_sha256"
python3 - "$incoming_package" "$build_stage" "$revision" "$build_branch" "$go_arch" <<'PY_RELEASE'
import hashlib
import pathlib
import shutil
import struct
import sys
import tarfile

package, stage, revision, branch, arch = sys.argv[1:]
binaries = {
    "liquidation-predictor": "liquidation_predictor_sha256",
    "market-collector": "market_collector_sha256",
}
stage = pathlib.Path(stage)
with tarfile.open(package, "r:gz") as archive:
    files = archive.getmembers()
    if len(files) != 3 or {f.name for f in files} != {"manifest.txt", *binaries} or not all(f.isfile() for f in files):
        sys.exit("unexpected release archive members")
    manifest_file = archive.getmember("manifest.txt")
    if manifest_file.size > 4096:
        sys.exit("oversized release manifest")
    manifest = dict(line.split("=", 1) for line in archive.extractfile(manifest_file).read().decode("utf-8").splitlines())
    for field, expected in (("revision", revision), ("branch", branch), ("architecture", arch)):
        if manifest.get(field) != expected:
            sys.exit(f"release {field} does not match the deployment target")
    machine = {"amd64": 62, "arm64": 183}[arch]
    for name, checksum_field in binaries.items():
        with archive.extractfile(name) as source, (stage / name).open("x+b") as target:
            header = source.read(20)
            if (len(header) != 20 or header[:6] != b"\x7fELF\x02\x01"
                    or struct.unpack_from("<H", header, 18)[0] != machine):
                sys.exit(f"{name} is not an ELF64 executable for Linux/{arch}")
            target.write(header)
            shutil.copyfileobj(source, target)
            target.seek(0)
            digest = hashlib.file_digest(target, "sha256").hexdigest()
            if digest != manifest.get(checksum_field):
                sys.exit(f"{name} checksum does not match the manifest")
PY_RELEASE
server_sha256="$(sha256sum "$build_stage/liquidation-predictor" | cut -d' ' -f1)"
collector_sha256="$(sha256sum "$build_stage/market-collector" | cut -d' ' -f1)"

git config --global --add safe.directory "$source_root" || true
git -C "$source_root" fetch origin "$build_branch"
if git -C "$source_root" show-ref --verify --quiet "refs/heads/$build_branch"; then
  git -C "$source_root" switch "$build_branch"
else
  git -C "$source_root" switch -c "$build_branch" --track "origin/$build_branch"
fi
git -C "$source_root" merge --ff-only "origin/$build_branch"
test "$(git -C "$source_root" rev-parse HEAD)" = "$revision"
test -z "$(git -C "$source_root" status --porcelain)"
git -C "$source_root" diff --check
cd "$source_root"

install -o "$builder" -g "$builder" -m 0640 "$incoming_package" "$build_stage/verified.tar.gz"
test "$(sha256sum "$build_stage/verified.tar.gz" | cut -d' ' -f1)" = "$package_sha256"
mv -f -- "$build_stage/verified.tar.gz" "$release_package"
echo "remote_release_package=$release_package"
echo "remote_release_package_sha256=$package_sha256"
mkdir -p "$backup"

backup_file() {
  local source="$1" name="$2"
  if [[ -f "$source" ]]; then
    install -o root -g root -m 0600 "$source" "$backup/$name"
  fi
}

backup_user_credentials() {
  local source="$1" target="$2"
  if [[ ! -d "$source" ]]; then
    return 0
  fi
  mkdir -m 0700 -p "$target"
  local file
  local files=()
  while IFS= read -r -d '' file; do
    install -D -o root -g root -m 0600 "$file" "$target/${file#"$source/"}"
    files+=("$target/${file#"$source/"}")
  done < <(find "$source" -type f -name '*-credentials*.json' -print0)
  find "$target" -type d -exec chmod 0700 {} +
  if ((${#files[@]} > 0)); then
    sha256sum "${files[@]}" > "$target.sha256"
  fi
}

update_coinglass_display() {
  local display_units=(coinglass-xvfb.service coinglass-browser.service)
  local active_units=() unit attempt
  local browser_was_active=false novnc_was_active=false

  for unit in "${display_units[@]}"; do
    # CoinGlass is optional. Leave hosts without the display stack alone.
    [[ -f "/etc/systemd/system/$unit" ]] || return 0
  done
  if cmp -s "deploy/${display_units[0]}" "/etc/systemd/system/${display_units[0]}" &&
     cmp -s "deploy/${display_units[1]}" "/etc/systemd/system/${display_units[1]}"; then
    return 0
  fi

  systemd-analyze verify "deploy/${display_units[0]}" "deploy/${display_units[1]}" || return 1
  for unit in "${display_units[@]}"; do
    backup_file "/etc/systemd/system/$unit" "$unit" || return 1
  done
  for unit in coinglass-xvfb.service coinglass-openbox.service coinglass-browser.service coinglass-vnc.service coinglass-novnc.service; do
    if systemctl is-active --quiet "$unit"; then
      active_units+=("$unit")
      case "$unit" in
        coinglass-browser.service) browser_was_active=true ;;
        coinglass-novnc.service) novnc_was_active=true ;;
      esac
    fi
  done

  if install -o root -g root -m 0644 "deploy/${display_units[0]}" "deploy/${display_units[1]}" /etc/systemd/system/ &&
     systemctl daemon-reload; then
    if ((${#active_units[@]} == 0)); then
      return 0
    fi
    if systemctl restart "${active_units[@]}"; then
      for ((attempt=0; attempt<15; attempt++)); do
        if { ! $browser_was_active || curl -fsS --max-time 2 http://127.0.0.1:9222/json/version >/dev/null; } &&
           { ! $novnc_was_active || curl -fsS --max-time 2 http://127.0.0.1:6080/vnc.html >/dev/null; }; then
          echo "coinglass_display_units=updated"
          return 0
        fi
        sleep 2
      done
    fi
  fi

  echo "CoinGlass display update failed; restoring previous units" >&2
  for unit in "${display_units[@]}"; do
    install -o root -g root -m 0644 "$backup/$unit" "/etc/systemd/system/$unit" || return 1
  done
  systemctl daemon-reload || return 1
  if ((${#active_units[@]} > 0)); then
    systemctl restart "${active_units[@]}" || return 1
  fi
  return 1
}

backup_file /etc/tv-okx-bot/data/orders.json tvbot-orders.json
backup_file "$legacy_root/data/binance-credentials.json" tvbot-binance-credentials.json
backup_file "$legacy_state/okx-credentials.json" tvbot-okx-credentials.json
backup_file "$legacy_state/upgrade-status.json" tvbot-upgrade-status.json
backup_file /etc/tv-okx-bot/config.json tvbot-config.json
backup_file /etc/liquidation-predictor.env liquidation-predictor.env
backup_file "$binary" liquidation-predictor
backup_file "$collector_binary" market-collector
update_coinglass_display
sha256sum "$backup"/* > "$backup/sha256.txt"
backup_user_credentials "$data_root/users" "$backup/tvbot-user-credentials"

# Database files are live application state and are intentionally not copied
# or snapshotted during deployment. An existing migration file, when present,
# is left untouched and is not recreated by later releases.
echo "database_backup=skipped"

# Maintenance migrations are run as root, while the services run as the
# liquidation user. Normalize only the known SQLite files so a newly created
# split database cannot make the next service restart read-only. This changes
# ownership only; deployment never copies or backs up live databases.
for database_file in \
  "$data_root/tvbot.db" "$data_root/tvbot.db-wal" "$data_root/tvbot.db-shm" \
  "$data_root/market.db" "$data_root/market.db-wal" "$data_root/market.db-shm" \
  "$data_root/liquidations.db" "$data_root/liquidations.db-wal" "$data_root/liquidations.db-shm" \
  "$data_root/alerts.db" "$data_root/alerts.db-wal" "$data_root/alerts.db-shm" \
  "$data_root/options.db" "$data_root/options.db-wal" "$data_root/options.db-shm" \
  "$data_root/volume.db" "$data_root/volume.db-wal" "$data_root/volume.db-shm" \
  "$data_root/models.db" "$data_root/models.db-wal" "$data_root/models.db-shm" \
  "$data_root/settings.db" "$data_root/settings.db-wal" "$data_root/settings.db-shm" \
  "$data_root/auth.db" "$data_root/auth.db-wal" "$data_root/auth.db-shm"; do
  if [[ -e "$database_file" ]]; then
    chown "$builder:$builder" "$database_file"
  fi
done

chown -R liquidation:liquidation "$app_root"

if [[ ! -f "$data_root/tvbot-config.json" ]]; then
  install -o liquidation -g liquidation -m 0600 /etc/tv-okx-bot/config.json "$data_root/tvbot-config.json"
fi
if [[ -f "$legacy_root/data/binance-credentials.json" && ! -f "$data_root/binance-credentials.json" ]]; then
  install -o liquidation -g liquidation -m 0600 "$legacy_root/data/binance-credentials.json" "$data_root/binance-credentials.json"
fi
if [[ -f "$legacy_state/okx-credentials.json" && ! -f "$data_root/okx-credentials.json" ]]; then
  install -o liquidation -g liquidation -m 0600 "$legacy_state/okx-credentials.json" "$data_root/okx-credentials.json"
fi

install -o "$builder" -g "$builder" -m 0755 "$build_stage/liquidation-predictor" "$new_binary"
install -o "$builder" -g "$builder" -m 0755 "$build_stage/market-collector" "$new_collector_binary"
test "$(sha256sum "$new_binary" | cut -d' ' -f1)" = "$server_sha256"
test "$(sha256sum "$new_collector_binary" | cut -d' ' -f1)" = "$collector_sha256"
mv -f -- "$new_binary" "$binary"
mv -f -- "$new_collector_binary" "$collector_binary"
echo "installed_binary_sha256=$server_sha256"
echo "installed_collector_sha256=$collector_sha256"

install -o root -g root -m 0644 deploy/liquidation-predictor.service /etc/systemd/system/liquidation-predictor.service
install -o root -g root -m 0644 deploy/market-collector.service /etc/systemd/system/market-collector.service
install -o root -g root -m 0644 deploy/liquidation-predictor.env /etc/liquidation-predictor.env
if [[ -f "$backup/liquidation-predictor.env" ]]; then
  # Preserve operator-managed authentication and tvorder webhook settings
  # when the checked-in baseline environment file is installed.  The
  # webhook token/nonce are generated credentials and must never be stored in
  # the repository or printed during an upgrade.  Python replaces complete
  # lines so secret values cannot be corrupted by sed delimiters or escapes.
  python3 - "$backup/liquidation-predictor.env" /etc/liquidation-predictor.env <<'PY'
import os
import sys
import tempfile
from pathlib import Path

source = Path(sys.argv[1])
target = Path(sys.argv[2])
keys = {
    "APP_AUTH_USERNAME",
    "APP_AUTH_PASSWORD_HASH",
    "APP_BINANCE_REST_BACKGROUND_MIN_INTERVAL",
    "APP_BINANCE_REST_MARKET_INFO_MIN_INTERVAL",
    "APP_STEADY_WEBHOOK_URL",
    "APP_STEADY_WEBHOOK_API_ID",
    "APP_STEADY_WEBHOOK_TARGET_EXCHANGE",
    "APP_STEADY_WEBHOOK_TRADE_ENV",
    "APP_STEADY_WEBHOOK_EXCHANGE",
    "APP_STEADY_WEBHOOK_INTERVAL",
    "APP_STEADY_WEBHOOK_TOKEN_NONCE",
    "APP_STEADY_WEBHOOK_TOKEN",
}
values = {}
for line in source.read_text(encoding="utf-8").splitlines():
    if "=" not in line:
        continue
    key, value = line.split("=", 1)
    if key in keys:
        values[key] = value

lines = []
seen = set()
for line in target.read_text(encoding="utf-8").splitlines():
    key = line.split("=", 1)[0] if "=" in line else ""
    if key in values:
        lines.append(f"{key}={values[key]}")
        seen.add(key)
    else:
        lines.append(line)
for key, value in values.items():
    if key not in seen:
        lines.append(f"{key}={value}")

fd, temp_name = tempfile.mkstemp(prefix="liquidation-predictor.env.", dir=str(target.parent), text=True)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as handle:
        handle.write("\n".join(lines) + "\n")
    os.chown(temp_name, 0, 0)
    os.chmod(temp_name, 0o644)
    os.replace(temp_name, target)
finally:
    try:
        os.unlink(temp_name)
    except FileNotFoundError:
        pass
PY
fi
install -o root -g root -m 0440 deploy/liquidation-predictor-upgrade.sudoers /etc/sudoers.d/liquidation-predictor-upgrade
install -o root -g root -m 0644 deploy/nginx-liquidation-locations.conf /etc/nginx/snippets/liquidation-locations.conf
install -o root -g root -m 0644 deploy/nginx-tvbot.lmitis.com /etc/nginx/sites-enabled/tv-okx-bot.conf
visudo -cf /etc/sudoers.d/liquidation-predictor-upgrade
nginx -t
systemctl daemon-reload
systemctl restart market-collector.service
systemctl restart liquidation-predictor.service

prune_old_backups() {
  local old_count remaining_count
  old_count="$(find "$data_root/backups" -mindepth 1 -maxdepth 1 -type d -name '20??????T??????Z-*' -mmin "+$backup_retention_minutes" -print | wc -l)"
  if ((old_count > 0)); then
    find "$data_root/backups" -mindepth 1 -maxdepth 1 -type d -name '20??????T??????Z-*' -mmin "+$backup_retention_minutes" -exec rm -rf -- {} +
  fi
  remaining_count="$(find "$data_root/backups" -mindepth 1 -maxdepth 1 -type d -name '20??????T??????Z-*' -mmin "+$backup_retention_minutes" -print | wc -l)"
  test "$remaining_count" -eq 0
  echo "backup_retention_days=$backup_retention_days"
  echo "old_backup_directories_removed=$old_count"
}

# SQLite recovery can hold the HTTP port closed for several minutes.
ready_deadline=$((SECONDS + 720))
echo "Waiting for service health and readiness for up to 12 minutes"
while (( SECONDS < ready_deadline )); do
  if systemctl is-active --quiet market-collector.service && systemctl is-active --quiet liquidation-predictor.service &&
     curl -fsS --max-time 4 http://127.0.0.1:9090/healthz >/dev/null 2>&1 &&
     curl -fsS --max-time 4 http://127.0.0.1:9090/readyz >/dev/null 2>&1; then
    prune_old_backups
    printf '%s\n' "$backup" > "$app_root/dashboard-backup-path"
    if [[ "$app_root" == /opt/Price-Prediction-Using-Liquidation-Levels ]]; then
      install -D -o root -g root -m 0755 deploy/cleanup_artifacts.py /usr/local/libexec/liquidation-cleanup.py
      install -o root -g root -m 0644 deploy/liquidation-artifact-cleanup.{service,timer} /etc/systemd/system/
      systemctl daemon-reload
      systemctl enable --now liquidation-artifact-cleanup.timer
    fi
    echo "deployed_revision=$revision"
    echo "backup=$backup"
    systemctl is-active liquidation-predictor.service
    exit 0
  fi
  sleep 2
done

echo "unified service did not become healthy; old tv-okx-bot service remains available for rollback" >&2
systemctl show liquidation-predictor.service market-collector.service -p Id -p ActiveState -p SubState -p MainPID >&2 || true
exit 1

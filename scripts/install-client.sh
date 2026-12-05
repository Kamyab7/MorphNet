#!/usr/bin/env bash
# Install the Linux desktop and its single-user privileged helper from a release.
# Sourceable for isolated fixture tests; no host changes occur when sourced.
set -euo pipefail
RELEASE_REPO=Kamyab7/MorphNet
RELEASE_VERSION=latest
CLIENT_USER=${SUDO_USER:-}
CLIENT_UID=
RELEASE_ARCH=
DRY_RUN=0
WORK_DIR=
APPLY_STARTED=0
INSTALL_SUCCEEDED=0
ROLLBACK_FAILED=0
WAS_ACTIVE=0
WAS_ENABLED=0
CLIENT=/usr/local/bin/morphnet
HELPER=/usr/local/libexec/morphnet-helper
UNIT=/etc/systemd/system/morphnet-helper.service
LAUNCHER=/usr/local/share/applications/morphnet.desktop
ICON=/usr/local/share/pixmaps/morphnet.png
SOCKET=/run/morphnet/helper.sock
MARKER='# Managed by MorphNet client installer.'

say() { printf '%s\n' "$*" >&2; }
die() { say "MorphNet client installer: $*"; return 1; }
usage() {
  cat <<'HELP'
Usage: sudo bash install-client.sh [options]

Installs a checksum-verified Linux desktop release and its privileged helper.
Supports Ubuntu 24.04+ / Debian 13+, amd64/arm64, with systemd-resolved already
active in stub mode. Run via sudo from your desktop user's account. Close the
app and disconnect before upgrading. Run morphnet afterward without sudo.

  --version TAG     Published release (default: latest stable)
  --repo OWNER/REPO Release repository (default: Kamyab7/MorphNet)
  --user USER       Desktop user (default: invoking sudo user; required as root)
  --dry-run         Preview without installing or changing anything
  --help            Show help
HELP
}
parse_args() {
  while (($#)); do
    case "$1" in
      --version|--repo|--user)
        (($# >= 2)) && [[ -n "$2" ]] || { die "missing value for $1"; return 1; }
        case "$1" in
          --version) RELEASE_VERSION=$2;; --repo) RELEASE_REPO=$2;; --user) CLIENT_USER=$2;;
        esac
        shift 2;;
      --dry-run) DRY_RUN=1; shift;;
      --help|-h) usage; return 2;;
      *) die 'unknown argument; use --help'; return 1;;
    esac
  done
  [[ "$RELEASE_VERSION" == latest || "$RELEASE_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] || { die 'expected a release version such as v0.1.1'; return 1; }
  [[ "$RELEASE_REPO" =~ ^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$ && "$RELEASE_REPO" != *..* ]] || { die 'invalid release repository'; return 1; }
  [[ "$CLIENT_USER" =~ ^[a-zA-Z_][a-zA-Z0-9_.-]*\$?$ ]] || { die 'use sudo from your desktop account, or specify --user USER'; return 1; }
}
resolve_user() {
  CLIENT_UID=$(id -u -- "$CLIENT_USER") || { die 'desktop user does not exist'; return 1; }
  [[ "$CLIENT_UID" =~ ^[0-9]+$ ]] && ((CLIENT_UID > 0 && CLIENT_UID < 4294967295)) || { die 'the desktop user must not be root'; return 1; }
}
check_platform() {
  [[ $(uname -s) == Linux ]] || { die 'Linux is required'; return 1; }
  case "$(uname -m)" in
    x86_64) RELEASE_ARCH=amd64;; aarch64|arm64) RELEASE_ARCH=arm64;;
    *) die 'only amd64/arm64 are supported'; return 1;;
  esac
  local distro version
  distro=$(sed -n 's/^ID=//p' /etc/os-release | tr -d '"')
  version=$(sed -n 's/^VERSION_ID=//p' /etc/os-release | tr -d '"')
  case "$distro:$version" in
    ubuntu:*) [[ "$version" =~ ^[0-9]+\.[0-9]+$ ]] && ((10#${version%%.*} >= 24)) || { die 'Ubuntu 24.04+ is required'; return 1; };;
    debian:*) [[ "$version" =~ ^[0-9]+(\.[0-9]+)?$ ]] && ((10#${version%%.*} >= 13)) || { die 'Debian 13+ is required'; return 1; };;
    *) die 'Ubuntu 24.04+ or Debian 13+ is required'; return 1;;
  esac
  [[ -d /run/systemd/system && -c /dev/net/tun ]] || { die 'a systemd host with /dev/net/tun is required'; return 1; }
  [[ $(readlink -f /etc/resolv.conf) == /run/systemd/resolve/stub-resolv.conf ]] || { die 'systemd-resolved stub mode is required: /etc/resolv.conf must link to /run/systemd/resolve/stub-resolv.conf; see docs/release-desktop.md'; return 1; }
  systemctl is-active --quiet systemd-resolved.service || { die 'systemd-resolved must be running'; return 1; }
}
check_existing_installation() {
  local file
  for file in "$CLIENT" "$HELPER" "$UNIT" "$LAUNCHER" "$ICON"; do
    [[ ! -L "$file" && ( ! -e "$file" || -f "$file" ) ]] || { die "unexpected file type at $file"; return 1; }
  done
  if [[ -e "$UNIT" ]]; then
    grep -Fxq "$MARKER" "$UNIT" || { die 'existing helper is not installer-managed; use the manual upgrade instructions'; return 1; }
    grep -Fxq "ExecStart=/usr/local/libexec/morphnet-helper --uid $CLIENT_UID" "$UNIT" || { die 'existing helper belongs to another desktop user'; return 1; }
  else
    [[ ! -e "$CLIENT" && ! -e "$HELPER" && ! -e "$LAUNCHER" ]] || { die 'existing unmanaged client files; use the manual upgrade instructions'; return 1; }
    ! systemctl cat morphnet-helper.service >/dev/null 2>&1 || { die 'another helper service already exists'; return 1; }
  fi
  # Do not replace an executable while the installed desktop is connected.
  local executable target
  for executable in /proc/[0-9]*/exe; do
    target=$(readlink "$executable" 2>/dev/null) || continue
    [[ "$target" != "$CLIENT" && "$target" != "$CLIENT (deleted)" ]] || { die 'close the MorphNet app before upgrading'; return 1; }
  done
}
install_dependencies() {
  apt-get update >&2
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-upgrade --no-install-recommends \
    ca-certificates curl python3 libgtk-4-1 libwebkitgtk-6.0-4 iproute2 nftables systemd-resolved >&2
}
fetch() { curl --fail --silent --show-error --location --retry 3 --connect-timeout 15 --max-time 300 --proto '=https' --proto-redir '=https' "$1" -o "$2"; }
download_client() {
  local tag=$RELEASE_VERSION asset base
  if [[ "$tag" == latest ]]; then
    fetch "https://api.github.com/repos/$RELEASE_REPO/releases/latest" "$WORK_DIR/release.json"
    tag=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag_name"])' "$WORK_DIR/release.json")
  fi
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] || { die 'invalid release tag'; return 1; }
  asset="morphnet-desktop_${tag}_linux_${RELEASE_ARCH}.tar.gz"
  base="https://github.com/$RELEASE_REPO/releases/download/$tag"
  say "Downloading MorphNet $tag for linux/$RELEASE_ARCH…"
  fetch "$base/$asset" "$WORK_DIR/$asset"
  fetch "$base/SHA256SUMS" "$WORK_DIR/SHA256SUMS"
  python3 - "$WORK_DIR" "$asset" <<'PY' || return 1
import hashlib,hmac,pathlib,re,sys,tarfile
root=pathlib.Path(sys.argv[1]); asset=sys.argv[2]
checks=[]
for line in (root/'SHA256SUMS').read_text().splitlines():
    entry=re.fullmatch(r'([0-9a-f]{64}) [ *](.+)',line)
    if entry and entry[2]==asset: checks.append(entry[1])
if len(checks)!=1 or not hmac.compare_digest(checks[0],hashlib.sha256((root/asset).read_bytes()).hexdigest()):
    sys.exit('MorphNet client installer: release checksum mismatch or missing/duplicate checksum')
with tarfile.open(root/asset,'r:gz') as package:
    for name in ('morphnet','morphnet-helper','morphnet-helper.service'):
        members=[m for m in package.getmembers() if m.name==name]
        if len(members)!=1 or not members[0].isfile():
            sys.exit('MorphNet client installer: invalid release archive member: '+name)
        (root/name).write_bytes(package.extractfile(members[0]).read())
    # Branding is optional for older archives, but never extract links or paths.
    icons=[m for m in package.getmembers() if m.name=='morphnet.png']
    if icons:
        if len(icons)!=1 or not icons[0].isfile():
            sys.exit('MorphNet client installer: invalid release archive member: morphnet.png')
        data=package.extractfile(icons[0]).read()
        if not data.startswith(b'\x89PNG\r\n\x1a\n'):
            sys.exit('MorphNet client installer: invalid release icon')
        (root/'morphnet.png').write_bytes(data)
PY
  chmod 0755 "$WORK_DIR/morphnet" "$WORK_DIR/morphnet-helper"
  "$WORK_DIR/morphnet-helper" --help > "$WORK_DIR/helper-help" 2>&1
  grep -Fq -- '-uid' "$WORK_DIR/helper-help" || { die 'release helper lacks user authorization'; return 1; }
}
render_files() {
  python3 - "$WORK_DIR" "$CLIENT_UID" "$MARKER" <<'PY'
import pathlib,sys
root=pathlib.Path(sys.argv[1]); uid=sys.argv[2]; marker=sys.argv[3]
text=(root/'morphnet-helper.service').read_text()
for expected in ('ExecStart=/usr/local/libexec/morphnet-helper --uid 1000',
                 'ExecStopPost=/usr/local/libexec/morphnet-helper --uid 1000 --cleanup'):
    if text.splitlines().count(expected)!=1:
        sys.exit('MorphNet client installer: unexpected helper service template')
    text=text.replace(expected,expected.replace('--uid 1000','--uid '+uid))
(root/'helper.service').write_text(marker+'\n'+text)
icon='morphnet' if (root/'morphnet.png').is_file() else 'network-vpn'
(root/'morphnet.desktop').write_text(f'''[Desktop Entry]
Type=Application
Name=MorphNet
Comment=Connect to a MorphNet VPN server
Exec=/usr/local/bin/morphnet
Icon={icon}
Terminal=false
Categories=Network;
StartupWMClass=morphnet
''')
PY
}
backup_file() { if [[ -e "$2" ]]; then cp -p -- "$2" "$WORK_DIR/$1.backup"; fi; }
restore_file() {
  if [[ -e "$WORK_DIR/$1.backup" ]]; then cp -p -- "$WORK_DIR/$1.backup" "$2"; else rm -f -- "$2"; fi
}
rollback() {
  say 'Helper startup failed; restoring the previous client and service…'
  local failed=0
  if [[ -e "$UNIT" ]] || ((WAS_ACTIVE)); then systemctl stop morphnet-helper.service || failed=1; fi
  if ((!WAS_ENABLED)) && [[ -e "$UNIT" ]]; then systemctl disable morphnet-helper.service >/dev/null 2>&1 || failed=1; fi
  restore_file client "$CLIENT" || failed=1
  restore_file helper "$HELPER" || failed=1
  restore_file unit "$UNIT" || failed=1
  restore_file launcher "$LAUNCHER" || failed=1
  restore_file icon "$ICON" || failed=1
  systemctl daemon-reload || failed=1
  if ((WAS_ENABLED)); then systemctl enable morphnet-helper.service || failed=1; fi
  if ((WAS_ACTIVE)); then systemctl start morphnet-helper.service || failed=1; fi
  if ((failed)); then
    ROLLBACK_FAILED=1
    say "Rollback needs administrator attention; backups retained in $WORK_DIR."
    return 1
  fi
}
finish() {
  local status=$?
  trap - EXIT INT TERM
  if ((APPLY_STARTED && !INSTALL_SUCCEEDED)); then rollback || true; fi
  if [[ -n "$WORK_DIR" ]] && ((!ROLLBACK_FAILED)); then rm -rf -- "$WORK_DIR"; fi
  exit "$status"
}
verify_helper() {
  systemctl is-active --quiet morphnet-helper.service &&
    [[ -S "$SOCKET" && $(stat -c '%u:%a' "$SOCKET") == "$CLIENT_UID:600" ]]
}
apply_installation() {
  backup_file client "$CLIENT"; backup_file helper "$HELPER"
  backup_file unit "$UNIT"; backup_file launcher "$LAUNCHER"
  backup_file icon "$ICON"
  if systemctl is-active --quiet morphnet-helper.service; then WAS_ACTIVE=1; fi
  if systemctl is-enabled --quiet morphnet-helper.service; then WAS_ENABLED=1; fi
  # Stop while the old binary/unit are still available for ExecStopPost cleanup.
  # A failed stop must not replace the recovery executable or journal.
  if [[ -e "$UNIT" ]]; then
    systemctl stop morphnet-helper.service || { die 'could not stop/clean up the old helper; files preserved; inspect journalctl -u morphnet-helper'; return 1; }
  fi
  APPLY_STARTED=1
  local src dst mode
  while read -r src dst mode; do
    install -o root -g root -m "$mode" "$WORK_DIR/$src" "$dst.new"
    mv -f -- "$dst.new" "$dst"
  done <<FILES
morphnet $CLIENT 0755
morphnet-helper $HELPER 0755
helper.service $UNIT 0644
morphnet.desktop $LAUNCHER 0644
FILES
  if [[ -f "$WORK_DIR/morphnet.png" ]]; then
    install -o root -g root -m 0644 "$WORK_DIR/morphnet.png" "$ICON.new"
    mv -f -- "$ICON.new" "$ICON"
  fi
  systemctl daemon-reload
  systemctl enable morphnet-helper.service
  systemctl start morphnet-helper.service
  local attempt
  for attempt in {1..100}; do
    if verify_helper; then
      INSTALL_SUCCEEDED=1
      say "MorphNet installed for $CLIENT_USER (UID $CLIENT_UID)."
      say 'Open MorphNet from your app menu, or run: morphnet (without sudo).'
      return 0
    fi
    sleep .1
  done
  die 'helper did not become ready; inspect journalctl -u morphnet-helper'
}
main() {
  local parse_status=0
  parse_args "$@" || parse_status=$?
  ((parse_status != 2)) || return 0
  ((parse_status == 0)) || return "$parse_status"
  resolve_user
  check_platform
  if ((DRY_RUN)); then
    say "Dry run: $RELEASE_REPO@$RELEASE_VERSION for linux/$RELEASE_ARCH; authorize $CLIENT_USER (UID $CLIENT_UID)."
    say "Would install $CLIENT, $HELPER, $UNIT and $LAUNCHER (plus $ICON when bundled)."
    return 0
  fi
  ((EUID == 0)) || { die 'run with sudo bash from your desktop account'; return 1; }
  export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
  umask 077
  exec 9>/run/morphnet-client-install.lock
  flock -n 9 || { die 'another client installer is running'; return 1; }
  check_existing_installation
  WORK_DIR=$(mktemp -d /tmp/morphnet-client-install.XXXXXXXX)
  trap finish EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  install_dependencies
  download_client
  render_files
  local directory
  for directory in /usr/local/bin /usr/local/libexec /usr/local/share/applications /usr/local/share/pixmaps /etc/systemd/system; do
    [[ -d "$directory" ]] || install -d -m 0755 "$directory"
  done
  apply_installation
}
if [[ ${BASH_SOURCE[0]:-$0} == "$0" ]]; then main "$@"; fi

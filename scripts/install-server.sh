#!/usr/bin/env bash
# Install MorphNet's IPv4 routing server on an Ubuntu/Debian systemd host.
# Intentionally sourceable for isolated tests; main runs only when executed.
set -euo pipefail

RELEASE_REPO=Kamyab7/MorphNet
RELEASE_VERSION=latest
ADVERTISE=
BIND_IP=
EGRESS=
PORT=8443
DRY_RUN=0
WORK_DIR=
APPLY_STARTED=0
INSTALL_SUCCEEDED=0
ROLLBACK_FAILED=0
WAS_ACTIVE=0
WAS_ENABLED=0
FORWARD_BEFORE=
BINARY=/usr/local/bin/morphnet-server
UNIT=/etc/systemd/system/morphnet-server.service
SYSCTL_FILE=/etc/sysctl.d/90-morphnet-forwarding.conf
STATE_DIR=/var/lib/morphnet
MARKER='# Managed by MorphNet installer.'

say() { printf '%s\n' "$*" >&2; }
die() { say "MorphNet installer: $*"; return 1; }
usage() {
  cat <<'HELP'
Usage: sudo bash install-server.sh [options]

Downloads a checksum-verified release, configures persistent IPv4 forwarding,
installs/enables its systemd service, and prints the private connection string.
Supports fresh Ubuntu/Debian systemd hosts, Linux amd64/arm64. Existing identity
is retained. Existing unmanaged services/files and active UFW/firewalld are refused.
DigitalOcean/provider firewalls must separately allow inbound TCP and UDP 8443.

  --advertise HOST  Public IPv4 or hostname (default: public uplink source IPv4)
  --bind IPV4       Local IPv4 for UDP (default: uplink source IPv4)
  --egress IFACE    Internet egress interface (default: current IPv4 route)
  --port PORT       TCP/UDP port, 1024-65535 (default: 8443)
  --version TAG     Published release tag, e.g. v1.2.3 (default: latest stable)
  --ref TAG         Alias for --version; branches/commits are no longer supported
  --repo OWNER/REPO GitHub release repository (default: Kamyab7/MorphNet)
  --dry-run         Show the configuration without installing/changing anything
  --help            Show help
HELP
}
parse_args() {
  while (($#)); do
    case "$1" in
      --advertise|--bind|--egress|--port|--version|--ref|--repo)
        (($# >= 2)) && [[ -n "$2" ]] || { die "missing value for $1"; return 1; }
        case "$1" in
          --advertise) ADVERTISE=$2;; --bind) BIND_IP=$2;; --egress) EGRESS=$2;;
          --port) PORT=$2;; --version|--ref) RELEASE_VERSION=$2;;
          --repo) RELEASE_REPO=$2;;
        esac
        shift 2;;
      --dry-run) DRY_RUN=1; shift;;
      --help|-h) usage; return 2;;
      *) die "unknown argument; use --help"; return 1;;
    esac
  done
  [[ "$PORT" =~ ^[0-9]{4,5}$ ]] && ((10#$PORT >= 1024 && 10#$PORT <= 65535)) || { die 'port must be 1024-65535'; return 1; }
  PORT=$((10#$PORT))
  [[ "$RELEASE_VERSION" == latest || "$RELEASE_VERSION" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] || { die 'expected a release version such as v1.2.3; branches/commits are no longer supported'; return 1; }
  [[ "$RELEASE_REPO" =~ ^[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$ && "$RELEASE_REPO" != *..* ]] || { die 'invalid release repository'; return 1; }
}
check_platform() {
  [[ $(uname -s) == Linux ]] || { die 'Linux is required'; return 1; }
  case "$(uname -m)" in
    x86_64) RELEASE_ARCH=amd64;;
    aarch64|arm64) RELEASE_ARCH=arm64;;
    *) die 'only Linux amd64 and arm64 are supported'; return 1;;
  esac
  # Distribution-owned file; do not source downloaded configuration as shell.
  local distro
  distro=$(sed -n 's/^ID=//p' /etc/os-release | tr -d '"')
  [[ "$distro" == ubuntu || "$distro" == debian ]] || { die 'Ubuntu or Debian is required'; return 1; }
  [[ -d /run/systemd/system ]] || { die 'a running systemd host is required (not a development container)'; return 1; }
  [[ -c /dev/net/tun ]] || { die '/dev/net/tun is unavailable; enable TUN support on this server'; return 1; }
}
check_existing_installation() {
  local file
  for file in "$BINARY" "$UNIT" "$SYSCTL_FILE"; do
    [[ ! -L "$file" && ( ! -e "$file" || -f "$file" ) ]] || { die "unexpected file type at $file"; return 1; }
  done
  if [[ -e "$UNIT" ]]; then
    grep -Fxq "$MARKER" "$UNIT" || { die 'existing service is not installer-managed; preserve it and use the manual setup guide'; return 1; }
  else
    [[ ! -e "$BINARY" && ! -e "$SYSCTL_FILE" ]] || { die 'existing unmanaged MorphNet binary/sysctl file; use the manual setup guide'; return 1; }
    ! systemctl cat morphnet-server.service >/dev/null 2>&1 || { die 'another MorphNet service already exists'; return 1; }
  fi
  if [[ -e "$SYSCTL_FILE" ]]; then
    grep -Fxq "$MARKER" "$SYSCTL_FILE" || { die 'existing forwarding configuration is not installer-managed'; return 1; }
  fi
  if command -v ufw >/dev/null && LC_ALL=C ufw status 2>/dev/null | grep -q '^Status: active'; then
    die 'active UFW detected; use the manual setup guide to preserve its inbound and forwarding policy'; return 1
  fi
  if systemctl is-active --quiet firewalld.service; then
    die 'active firewalld detected; use the manual setup guide to preserve its policy'; return 1
  fi
}
install_dependencies() {
  say 'Installing server runtime/network dependencies…'
  apt-get update >&2
  DEBIAN_FRONTEND=noninteractive apt-get install -y --no-upgrade --no-install-recommends ca-certificates curl iproute2 nftables python3 >&2
}
discover_network() {
  local route
  route=$(ip -4 -j route get 1.1.1.1) || { die 'cannot find the IPv4 internet uplink'; return 1; }
  # This is a local route lookup, not a request to an external IP-discovery site.
  local detected_interface detected_ip
  read -r detected_interface detected_ip < <(python3 -c '
import json,sys
r=json.load(sys.stdin)[0]
print(r.get("dev",""), r.get("prefsrc",r.get("src","")))
' <<<"$route")
  EGRESS=${EGRESS:-$detected_interface}
  BIND_IP=${BIND_IP:-$detected_ip}
  ADVERTISE=${ADVERTISE:-$detected_ip}
  python3 - "$EGRESS" "$BIND_IP" "$ADVERTISE" <<'PY' || return 1
import ipaddress,re,sys
iface,bind,advertise=sys.argv[1:]
if not re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9_.-]{0,14}',iface) or iface.startswith('mn-'):
    sys.exit('MorphNet installer: invalid egress interface')
try:
    address=ipaddress.IPv4Address(bind)
    if address.is_unspecified or address.is_multicast or address.is_loopback or address.is_link_local:
        raise ValueError()
except ValueError:
    sys.exit('MorphNet installer: --bind must be a usable local IPv4')
try:
    public=ipaddress.IPv4Address(advertise)
    if not public.is_global or public.is_multicast or public.is_unspecified: raise ValueError()
except ValueError:
    # Reject numeric-looking bad IPs and shell/systemd metacharacters as well.
    if len(advertise)>253 or re.fullmatch(r'[0-9.]+',advertise) or '.' not in advertise or not all(
        re.fullmatch(r'[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?',label)
        for label in advertise.split('.')
    ):
        sys.exit('MorphNet installer: no public IPv4 detected; supply --advertise YOUR_PUBLIC_IP_OR_HOSTNAME')
PY
  ip link show dev "$EGRESS" >/dev/null || { die 'egress interface does not exist'; return 1; }
  ip -4 -j addr show | python3 -c '
import json,sys
wanted=sys.argv[1]
if not any(a.get("local")==wanted for link in json.load(sys.stdin) for a in link.get("addr_info",[])):
    sys.exit("MorphNet installer: --bind is not assigned to a local interface")
' "$BIND_IP" || return 1
}
fetch() { curl --fail --silent --show-error --location --retry 3 --connect-timeout 15 --max-time 300 --proto '=https' --proto-redir '=https' "$1" -o "$2"; }
download_server() {
  local tag=$RELEASE_VERSION asset base
  if [[ "$tag" == latest ]]; then
    fetch "https://api.github.com/repos/$RELEASE_REPO/releases/latest" "$WORK_DIR/release.json"
    tag=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag_name"])' "$WORK_DIR/release.json")
  fi
  [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] || { die 'GitHub did not return a valid release version'; return 1; }
  asset="morphnet-server_${tag}_linux_${RELEASE_ARCH}.tar.gz"
  base="https://github.com/$RELEASE_REPO/releases/download/$tag"
  say "Downloading MorphNet $tag for linux/$RELEASE_ARCH…"
  fetch "$base/$asset" "$WORK_DIR/$asset"
  fetch "$base/SHA256SUMS" "$WORK_DIR/SHA256SUMS"
  # Select exactly this asset; never let a downloaded manifest name local paths.
  python3 - "$WORK_DIR/SHA256SUMS" "$asset" "$WORK_DIR/$asset" <<'PYVERIFY' || return 1
import hashlib,hmac,pathlib,re,sys
manifest,asset,archive=sys.argv[1:]
matches=[]
for line in pathlib.Path(manifest).read_text().splitlines():
    entry=re.fullmatch(r'([0-9a-f]{64}) [ *](.+)',line)
    if entry and entry[2]==asset: matches.append(entry[1])
if len(matches)!=1 or not hmac.compare_digest(matches[0],hashlib.sha256(pathlib.Path(archive).read_bytes()).hexdigest()):
    sys.exit('MorphNet installer: release checksum mismatch or missing/duplicate checksum')
PYVERIFY
  # Copy only regular expected files, rejecting symlinks, links and duplicates.
  python3 - "$WORK_DIR/$asset" "$WORK_DIR" <<'PYEXTRACT' || return 1
import pathlib,sys,tarfile
archive,destination=sys.argv[1:]
with tarfile.open(archive,'r:gz') as package:
    for name in ('morphnet-server','morphnet-server.service'):
        members=[m for m in package.getmembers() if m.name==name]
        if len(members)!=1 or not members[0].isfile():
            sys.exit('MorphNet installer: invalid release archive member: '+name)
        pathlib.Path(destination,name).write_bytes(package.extractfile(members[0]).read())
PYEXTRACT
  chmod 0755 "$WORK_DIR/morphnet-server"
  "$WORK_DIR/morphnet-server" --help > "$WORK_DIR/server-help" 2>&1
  grep -Fq -- 'write-connection-file' "$WORK_DIR/server-help" || { die 'release lacks private connection-file output support'; return 1; }
  printf '%s\n' "$tag" > "$WORK_DIR/version"
}
render_unit() {
  python3 - "$1" "$2" "$ADVERTISE" "$BIND_IP" "$EGRESS" "$PORT" "$MARKER" <<'PY'
import pathlib,sys
src,dst,advertise,bind,egress,port,marker=sys.argv[1:]
text=pathlib.Path(src).read_text()
expected='ExecStart=/usr/local/bin/morphnet-server '
lines=text.splitlines()
if sum(line.startswith(expected) for line in lines)!=1:
    sys.exit('MorphNet installer: unexpected server service template')
args=f'--listen :{port} --advertise {advertise}:{port} --udp-listen {bind}:{port} --routing --egress {egress} --state-dir /var/lib/morphnet --write-connection-file'
lines=[expected+args if line.startswith(expected) else line for line in lines]
pathlib.Path(dst).write_text(marker+'\n'+'\n'.join(lines)+'\n')
PY
}
verify_server() {
  # Credentials travel only to the loopback HTTPS server, after validating its
  # exact certificate pin. Do not send the connection string as a process arg.
  python3 - "$STATE_DIR/connection.txt" "$ADVERTISE:$PORT" "$PORT" <<'PY'
import base64,hashlib,hmac,http.client,json,pathlib,ssl,sys
try:
    raw=pathlib.Path(sys.argv[1]).read_text().strip()
    prefix='morphnet://v1/'
    if not raw.startswith(prefix):sys.exit(1)
    encoded=raw[len(prefix):]
    profile=json.loads(base64.urlsafe_b64decode(encoded+'='*(-len(encoded)%4)))
    if profile['endpoint']!=sys.argv[2]:sys.exit(1)
    ctx=ssl.SSLContext(ssl.PROTOCOL_TLS_CLIENT)
    ctx.check_hostname=False
    ctx.verify_mode=ssl.CERT_NONE
    ctx.minimum_version=ssl.TLSVersion.TLSv1_3
    conn=http.client.HTTPSConnection('127.0.0.1',int(sys.argv[3]),timeout=1,context=ctx)
    try:
        conn.connect()
        fingerprint=hashlib.sha256(conn.sock.getpeercert(binary_form=True)).hexdigest()
        if not hmac.compare_digest(fingerprint,profile['fingerprint']):sys.exit(1)
        conn.request('GET','/v1/info',headers={'Authorization':'Bearer '+profile['token']})
        reply=conn.getresponse()
        if reply.status!=200:sys.exit(1)
        data=reply.read(16385)
        if len(data)>16384 or json.loads(data).get('vpnAvailable') is not True:sys.exit(1)
    finally:conn.close()
except Exception:
    sys.exit(1)
PY
}
prepare_state_directory() {
  # Ubuntu systemd 255 opens StandardOutput files before creating StateDirectory.
  # Also keep this explicit for upgrades from the previous stdout-file unit.
  [[ ! -L "$STATE_DIR" && ( ! -e "$STATE_DIR" || -d "$STATE_DIR" ) ]] || { die 'unexpected server state directory type'; return 1; }
  if [[ ! -d "$STATE_DIR" ]]; then mkdir -m 0700 -- "$STATE_DIR"; fi
  # Secure the directory without replacing or deleting any existing identity.
  chmod 0700 -- "$STATE_DIR"
}
backup_file() { if [[ -e "$2" ]]; then cp -p -- "$2" "$WORK_DIR/$1.backup"; fi; }
restore_file() {
  if [[ -e "$WORK_DIR/$1.backup" ]]; then cp -p -- "$WORK_DIR/$1.backup" "$2"; else rm -f -- "$2"; fi
}
rollback() {
  say 'Startup failed; restoring the previous service, files and forwarding value…'
  local failed=0
  if [[ -e "$UNIT" ]] || ((WAS_ACTIVE)); then
    systemctl stop morphnet-server.service || failed=1
  fi
  if ((!WAS_ENABLED)) && [[ -e "$UNIT" ]]; then
    systemctl disable morphnet-server.service >/dev/null 2>&1 || failed=1
  fi
  restore_file binary "$BINARY" || failed=1
  restore_file unit "$UNIT" || failed=1
  restore_file sysctl "$SYSCTL_FILE" || failed=1
  systemctl daemon-reload || failed=1
  if ((WAS_ENABLED)); then systemctl enable morphnet-server.service || failed=1; fi
  sysctl -w "net.ipv4.ip_forward=$FORWARD_BEFORE" >/dev/null || failed=1
  if ((WAS_ACTIVE)); then systemctl start morphnet-server.service || failed=1; fi
  # Never delete identity.json: preserve both existing and newly issued credentials.
  if ((failed)); then
    ROLLBACK_FAILED=1
    say "Rollback needs administrator attention; backups retained in $WORK_DIR."
    return 1
  fi
}
finish() {
  local status=$?
  trap - EXIT INT TERM
  if ((APPLY_STARTED && !INSTALL_SUCCEEDED)); then
    journalctl -u morphnet-server.service -n 30 --no-pager -o cat >&2 || true
    rollback || true
  fi
  if [[ -n "$WORK_DIR" ]] && ((!ROLLBACK_FAILED)); then rm -rf -- "$WORK_DIR"; fi
  exit "$status"
}
apply_installation() {
  backup_file binary "$BINARY"; backup_file unit "$UNIT"; backup_file sysctl "$SYSCTL_FILE"
  if systemctl is-active --quiet morphnet-server.service; then WAS_ACTIVE=1; fi
  if systemctl is-enabled --quiet morphnet-server.service; then WAS_ENABLED=1; fi
  FORWARD_BEFORE=$(sysctl -n net.ipv4.ip_forward)
  [[ "$FORWARD_BEFORE" == 0 || "$FORWARD_BEFORE" == 1 ]] || { die 'unexpected forwarding state'; return 1; }
  prepare_state_directory
  APPLY_STARTED=1
  if [[ -e "$UNIT" ]]; then systemctl stop morphnet-server.service; fi
  # Install atomically; systemd never sees a partial binary or unit.
  install -m 0755 "$WORK_DIR/morphnet-server" "$BINARY.new"
  mv -f -- "$BINARY.new" "$BINARY"
  install -m 0644 "$WORK_DIR/server.service" "$UNIT.new"
  mv -f -- "$UNIT.new" "$UNIT"
  printf '%s\nnet.ipv4.ip_forward=1\n' "$MARKER" > "$WORK_DIR/forwarding.conf"
  install -m 0644 "$WORK_DIR/forwarding.conf" "$SYSCTL_FILE"
  sysctl -w net.ipv4.ip_forward=1 >/dev/null
  systemctl daemon-reload
  systemctl enable morphnet-server.service
  systemctl start morphnet-server.service
  # The server atomically publishes this after setup; verify the live pinned
  # server before accepting an existing file left by a previous run.
  local attempt invitation
  for attempt in {1..100}; do
    if systemctl is-active --quiet morphnet-server.service && [[ -s "$STATE_DIR/connection.txt" ]]; then
      invitation=$(cat "$STATE_DIR/connection.txt")
      if [[ "$invitation" == morphnet://v1/* && "$invitation" != *$'\n'* ]] && verify_server; then
        INSTALL_SUCCEEDED=1
        say "MorphNet is running at $ADVERTISE:$PORT (UDP bound to $BIND_IP, egress $EGRESS)."
        say "Allow TCP and UDP $PORT in your provider's cloud firewall."
        say 'Copy this private connection string into the Linux desktop app:'
        printf '%s\n' "$invitation"
        return 0
      fi
    fi
    sleep .2
  done
  die 'service did not become ready; inspect journalctl -u morphnet-server'
}
main() {
  local parse_status=0
  parse_args "$@" || parse_status=$?
  ((parse_status != 2)) || return 0
  ((parse_status == 0)) || return "$parse_status"
  check_platform
  if ((DRY_RUN)); then
    command -v ip >/dev/null && command -v python3 >/dev/null || { die '--dry-run needs iproute2 and python3 already installed'; return 1; }
    discover_network
    say "Dry run: release $RELEASE_REPO@$RELEASE_VERSION; linux/$RELEASE_ARCH (SHA-256 verified)."
    say "Would install $BINARY and $UNIT; enable persistent IPv4 forwarding; start TCP/UDP $PORT."
    say "Advertise $ADVERTISE:$PORT; bind UDP $BIND_IP:$PORT; egress $EGRESS."
    say 'No packages, files, service state or network settings changed.'
    return 0
  fi
  ((EUID == 0)) || { die 'run with sudo bash (or as root)'; return 1; }
  export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
  umask 077
  exec 9>/run/morphnet-install.lock
  flock -n 9 || { die 'another installer is already running'; return 1; }
  check_existing_installation
  WORK_DIR=$(mktemp -d /tmp/morphnet-install.XXXXXXXX)
  trap finish EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  install_dependencies
  discover_network
  download_server
  render_unit "$WORK_DIR/morphnet-server.service" "$WORK_DIR/server.service"
  local directory
  for directory in /usr/local/bin /etc/systemd/system /etc/sysctl.d; do
    [[ -d "$directory" ]] || install -d -m 0755 "$directory"
  done
  apply_installation
}

if [[ ${BASH_SOURCE[0]:-$0} == "$0" ]]; then main "$@"; fi

#!/usr/bin/env bash
# All installed files and service/sysctl state below are disposable fixtures.
# This never runs apt, systemd mutations, forwarding changes or network rules.
set -euo pipefail
REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
if [[ ${1:-} != --case ]]; then
  for name in arguments stdin network rejection install rerun settings-preservation rollback-new rollback-update rollback-database rollback-incomplete release-latest release-pinned release-arm64 checksum release-missing-checksum release-duplicate-checksum release-invalid-archive release-unavailable; do
    bash "$0" --case "$name"
    printf 'PASS installer: %s\n' "$name"
  done
  python3 "$REPO_ROOT/scripts/test-install-health.py"
  exit
fi
source "$REPO_ROOT/scripts/install-server.sh"
TEST_ROOT=$(mktemp -d)
trap 'rm -rf -- "$TEST_ROOT"' EXIT
WORK_DIR="$TEST_ROOT/work"
BINARY="$TEST_ROOT/bin/morphnet-server"
UNIT="$TEST_ROOT/systemd/morphnet-server.service"
SYSCTL_FILE="$TEST_ROOT/sysctl/90-morphnet-forwarding.conf"
STATE_DIR="$TEST_ROOT/state"
mkdir -p "$WORK_DIR" "$(dirname "$BINARY")" "$(dirname "$UNIT")" "$(dirname "$SYSCTL_FILE")"
printf 0 > "$TEST_ROOT/active"
printf 0 > "$TEST_ROOT/enabled"
printf 0 > "$TEST_ROOT/forward"
ADVERTISE=vpn.example.com
BIND_IP=8.8.8.8
EGRESS=eth0
PORT=8443
printf 'new executable\n' > "$WORK_DIR/morphnet-server"
render_unit "$REPO_ROOT/deploy/morphnet-server.service" "$WORK_DIR/server.service"

systemctl() {
  printf '%s\n' "$*" >> "$TEST_ROOT/service.calls"
  case "$1" in
    is-active)
      [[ ${*: -1} != firewalld.service ]] || return 3
      [[ $(cat "$TEST_ROOT/active") == 1 ]];;
    is-enabled) [[ $(cat "$TEST_ROOT/enabled") == 1 ]];;
    cat) [[ -f "$UNIT" ]];;
    stop) [[ -f "$UNIT" ]] || return 5; printf 0 > "$TEST_ROOT/active";;
    start)
      # Reproduce 209/STDOUT when the parent directory is absent; the installer
      # must create it before invoking systemctl, not rely on this mock to do so.
      [[ -d "$STATE_DIR" && $(stat -c %a "$STATE_DIR") == 700 ]] || return 209
      if [[ -f "$TEST_ROOT/fail-start" ]]; then
        if [[ -f "$STATE_DIR/dashboard.db" ]]; then
          python3 - "$STATE_DIR/dashboard.db" <<'PYDB'
import sqlite3,sys
with sqlite3.connect(sys.argv[1]) as db:
    db.execute("UPDATE fixture SET value = 'changed during failed upgrade'")
PYDB
        fi
        rm "$TEST_ROOT/fail-start"; return 1
      fi
      if [[ ! -e "$STATE_DIR/identity.json" ]]; then printf 'identity preserved\n' > "$STATE_DIR/identity.json"; fi
      printf 1 > "$TEST_ROOT/active"
      printf 'morphnet://v1/test-only\n' > "$STATE_DIR/connection.txt";;
    enable) printf 1 > "$TEST_ROOT/enabled";;
    disable) [[ -f "$UNIT" ]] || return 5; printf 0 > "$TEST_ROOT/enabled";;
    daemon-reload) :;;
    *) printf 'unexpected systemctl command\n' >&2; return 1;;
  esac
}
journalctl() { :; }  # Never read the host journal from a fixture test.
sysctl() {
  case "$1" in
    -n) cat "$TEST_ROOT/forward";;
    -w) printf '%s' "${2##*=}" > "$TEST_ROOT/forward";;
    *) return 1;;
  esac
}
ufw() { printf 'Status: inactive\n'; }
verify_server() { [[ $(cat "$TEST_ROOT/active") == 1 ]]; }
sleep() { :; }
ip() {
  case "$*" in
    '-4 -j route get 1.1.1.1') printf '[{"dev":"eth0","prefsrc":"8.8.8.8"}]\n';;
    'link show dev eth0') :;;
    '-4 -j addr show') printf '[{"addr_info":[{"local":"8.8.8.8"}]}]\n';;
    *) return 1;;
  esac
}
old_install() {
  mkdir -m 0700 -p "$STATE_DIR"
  printf 'identity preserved\n' > "$STATE_DIR/identity.json"
  printf 'old executable\n' > "$BINARY"
  printf '%s\nold service\n' "$MARKER" > "$UNIT"
  printf '%s\nnet.ipv4.ip_forward=1\n' "$MARKER" > "$SYSCTL_FILE"
  chmod 0640 "$UNIT"
  printf 1 > "$TEST_ROOT/active"
  printf 1 > "$TEST_ROOT/enabled"
  printf 1 > "$TEST_ROOT/forward"
  cp -p "$BINARY" "$TEST_ROOT/old.binary"
  cp -p "$UNIT" "$TEST_ROOT/old.unit"
  cp -p "$SYSCTL_FILE" "$TEST_ROOT/old.sysctl"
}
case "$2" in
  arguments)
    for arg in '--port 0' '--port 65536' '--port 22' '--ref ../master' '--ref bad;command' '--ref master' '--version ../v1.0.0' '--version v1' '--repo ../MorphNet' '--unknown'; do
      # Values contain no expansions: intentional word splitting tests CLI parsing.
      if parse_args $arg >/dev/null 2>&1; then printf 'accepted invalid input: %s\n' "$arg" >&2; exit 1; fi
    done
    if parse_args --bind >/dev/null 2>&1; then exit 1; fi
    parse_args --port 08443 --ref v1.2.3-rc.1 --repo example/MorphNet
    [[ "$PORT" == 8443 && "$RELEASE_VERSION" == v1.2.3-rc.1 && "$RELEASE_REPO" == example/MorphNet ]]
    parse_args --version v2.0.0
    [[ "$RELEASE_VERSION" == v2.0.0 ]];;
  stdin)
    bash -s -- --help < "$REPO_ROOT/scripts/install-server.sh" > "$TEST_ROOT/help"
    grep -Fq "Usage: sudo bash" "$TEST_ROOT/help"
    if bash -s -- --port 0 < "$REPO_ROOT/scripts/install-server.sh" > "$TEST_ROOT/bad" 2>&1; then exit 1; fi
    grep -Fq "port must be" "$TEST_ROOT/bad";;
  network)
    ADVERTISE=; BIND_IP=; EGRESS=
    discover_network
    [[ "$ADVERTISE" == 8.8.8.8 && "$BIND_IP" == 8.8.8.8 && "$EGRESS" == eth0 ]]
    for bad in 'evil.example;command' '$(id).example' '127.0.0.1' '224.0.0.1' '0.0.0.0' '192.168.1.1' '8.8.8.999' 'vpn.%n.example'; do
      ADVERTISE=$bad
      if discover_network >/dev/null 2>&1; then printf 'accepted invalid endpoint: %s\n' "$bad" >&2; exit 1; fi
    done;;
  rejection)
    printf 'administrator service\n' > "$UNIT"
    if check_existing_installation >/dev/null 2>&1; then exit 1; fi
    grep -Fxq 'administrator service' "$UNIT"
    rm "$UNIT"
    ufw() { printf 'Status: active\n'; }
    if check_existing_installation >/dev/null 2>&1; then exit 1; fi;;
  install|rerun)
    [[ "$2" != rerun ]] || old_install
    check_existing_installation
    if [[ "$2" == install ]]; then [[ ! -e "$STATE_DIR" ]]; fi
    apply_installation > "$TEST_ROOT/output"
    [[ "$INSTALL_SUCCEEDED" == 1 && $(cat "$TEST_ROOT/active") == 1 && $(cat "$TEST_ROOT/enabled") == 1 && $(cat "$TEST_ROOT/forward") == 1 ]]
    [[ $(stat -c %a "$STATE_DIR") == 700 ]]
    grep -Fxq 'StandardOutput=null' "$UNIT"
    grep -Fq -- '--write-connection-file' "$UNIT"
    cmp "$WORK_DIR/morphnet-server" "$BINARY"
    grep -Fq -- '--advertise vpn.example.com:8443 --udp-listen 8.8.8.8:8443 --routing --egress eth0' "$UNIT"
    grep -Fxq "$MARKER" "$SYSCTL_FILE"
    grep -Fxq 'identity preserved' "$STATE_DIR/identity.json"
    grep -Fxq 'morphnet://v1/test-only' "$TEST_ROOT/output";;
  settings-preservation)
    old_install
    export TEST_ROOT
    parse_args --dashboard-port 9555
    render_unit "$REPO_ROOT/deploy/morphnet-server.service" "$WORK_DIR/server.service"
    printf '%s\n' '--dashboard-listen' > "$WORK_DIR/server-help"
    cat > "$WORK_DIR/morphnet-server" <<'PYBINARY'
#!/usr/bin/env python3
import json,os,pathlib,sys
pathlib.Path(os.environ['TEST_ROOT'],'configure-args.json').write_text(json.dumps(sys.argv[1:]))
PYBINARY
    python3 - "$STATE_DIR/dashboard.db" <<'PYDB'
import json,sqlite3,sys
network={'listen':':9443','advertise':'saved.example.com:9443','udpListen':'8.8.8.8:9443','udpAdvertise':'saved.example.com:9443','dashboardListen':'127.0.0.1:9444','egress':'saved0','routing':True}
with sqlite3.connect(sys.argv[1]) as db:
    db.execute('CREATE TABLE setting_rows (id INTEGER PRIMARY KEY, data TEXT)')
    db.execute('INSERT INTO setting_rows VALUES (1,?)',(json.dumps({'network':network}),))
PYDB
    apply_installation > "$TEST_ROOT/output"
    python3 - "$TEST_ROOT/configure-args.json" <<'PYARGS'
import json,pathlib,sys
args=json.loads(pathlib.Path(sys.argv[1]).read_text())
assert args[-2:]==['--dashboard-listen','127.0.0.1:9555'],args
assert '--listen' not in args and '--advertise' not in args and '--egress' not in args,args
PYARGS
    ;;
  rollback-new|rollback-update|rollback-database)
    [[ "$2" == rollback-new ]] || old_install
    if [[ "$2" == rollback-database ]]; then
      python3 - "$STATE_DIR/dashboard.db" <<'PYDB'
import sqlite3,sys
with sqlite3.connect(sys.argv[1]) as db:
    db.execute('CREATE TABLE fixture (value TEXT)')
    db.execute("INSERT INTO fixture VALUES ('preserved')")
PYDB
      chmod 0600 "$STATE_DIR/dashboard.db"
      cp -p "$STATE_DIR/dashboard.db" "$TEST_ROOT/old.database"
    fi
    touch "$TEST_ROOT/fail-start"
    # Use a standalone child, not an `if function` call which disables Bash -e.
    set +e
    (
      set -e
      trap 'status=$?; if ((APPLY_STARTED && !INSTALL_SUCCEEDED)); then rollback; fi; exit "$status"' EXIT
      apply_installation
    ) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    [[ "$status" != 0 ]]
    if [[ "$2" != rollback-new ]]; then
      cmp "$TEST_ROOT/old.binary" "$BINARY"
      cmp "$TEST_ROOT/old.unit" "$UNIT"
      cmp "$TEST_ROOT/old.sysctl" "$SYSCTL_FILE"
      [[ $(stat -c %a "$UNIT") == 640 && $(cat "$TEST_ROOT/active") == 1 && $(cat "$TEST_ROOT/enabled") == 1 && $(cat "$TEST_ROOT/forward") == 1 ]]
    else
      [[ ! -e "$BINARY" && ! -e "$UNIT" && ! -e "$SYSCTL_FILE" ]]
      [[ $(cat "$TEST_ROOT/active") == 0 && $(cat "$TEST_ROOT/enabled") == 0 && $(cat "$TEST_ROOT/forward") == 0 ]]
    fi
    if [[ "$2" != rollback-new ]]; then
      grep -Fxq 'identity preserved' "$STATE_DIR/identity.json"
      if [[ "$2" == rollback-database ]]; then
        python3 - "$STATE_DIR/dashboard.db" <<'PYDB'
import sqlite3,sys
with sqlite3.connect(sys.argv[1]) as db:
    assert db.execute('SELECT value FROM fixture').fetchone()[0] == 'preserved'
PYDB
        [[ $(stat -c %a "$STATE_DIR/dashboard.db") == 600 ]]
      fi
    else
      [[ -d "$STATE_DIR" && ! -e "$STATE_DIR/identity.json" ]]
    fi;;
  rollback-incomplete)
    old_install
    backup_file binary "$BINARY"; backup_file unit "$UNIT"; backup_file sysctl "$SYSCTL_FILE"
    printf 'new executable\n' > "$BINARY"
    printf 'new service\n' > "$UNIT"
    restore_file() {
      [[ "$1" != binary ]] || return 1  # Inject a failed file restoration.
      cp -p -- "$WORK_DIR/$1.backup" "$2"
    }
    FORWARD_BEFORE=0; WAS_ACTIVE=1; WAS_ENABLED=1; APPLY_STARTED=1
    set +e
    (set -e; trap finish EXIT; exit 1) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    [[ "$status" == 1 && -f "$WORK_DIR/binary.backup" ]]
    cmp "$TEST_ROOT/old.unit" "$UNIT"
    cmp "$TEST_ROOT/old.sysctl" "$SYSCTL_FILE"
    [[ $(cat "$TEST_ROOT/forward") == 0 && $(cat "$TEST_ROOT/active") == 1 ]]
    grep -Fq 'backups retained' "$TEST_ROOT/errors";;
  release-*|checksum)
    RELEASE_ARCH=amd64
    [[ "$2" != release-arm64 ]] || RELEASE_ARCH=arm64
    fixture_tag=v1.2.3
    if [[ "$2" == release-pinned ]]; then
      fixture_tag=v1.2.3-rc.1
      RELEASE_VERSION=$fixture_tag
    fi
    fixture_asset="morphnet-server_${fixture_tag}_linux_${RELEASE_ARCH}.tar.gz"
    mkdir "$TEST_ROOT/package"
    printf '#!/usr/bin/env bash\nprintf "write-connection-file\\n"\n' > "$TEST_ROOT/package/morphnet-server"
    cp "$REPO_ROOT/deploy/morphnet-server.service" "$TEST_ROOT/package/morphnet-server.service"
    if [[ "$2" == release-invalid-archive ]]; then
      rm "$TEST_ROOT/package/morphnet-server"
      ln -s /etc/passwd "$TEST_ROOT/package/morphnet-server"
    fi
    tar -czf "$TEST_ROOT/$fixture_asset" -C "$TEST_ROOT/package" morphnet-server morphnet-server.service
    (cd "$TEST_ROOT"; sha256sum "$fixture_asset") > "$TEST_ROOT/SHA256SUMS"
    case "$2" in
      checksum) printf 'corrupted download\n' >> "$TEST_ROOT/$fixture_asset";;
      release-missing-checksum) printf '' > "$TEST_ROOT/SHA256SUMS";;
      release-duplicate-checksum) cat "$TEST_ROOT/SHA256SUMS" >> "$TEST_ROOT/duplicate"; cat "$TEST_ROOT/duplicate" >> "$TEST_ROOT/SHA256SUMS";;
    esac
    fetch() {
      printf '%s\n' "$1" >> "$TEST_ROOT/fetch.calls"
      case "$1" in
        "https://api.github.com/repos/$RELEASE_REPO/releases/latest")
          [[ "$RELEASE_VERSION" == latest ]] || return 1
          printf '{"tag_name":"%s"}\n' "$fixture_tag" > "$2";;
        "https://github.com/$RELEASE_REPO/releases/download/$fixture_tag/$fixture_asset")
          [[ "${TEST_CASE}" != release-unavailable ]] || return 22
          cp "$TEST_ROOT/$fixture_asset" "$2";;
        "https://github.com/$RELEASE_REPO/releases/download/$fixture_tag/SHA256SUMS") cp "$TEST_ROOT/SHA256SUMS" "$2";;
        *) return 1;;
      esac
    }
    TEST_CASE=$2
    set +e
    (set -e; download_server) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    case "$2" in
      release-latest|release-pinned|release-arm64)
        [[ "$status" == 0 ]] || { cat "$TEST_ROOT/errors" >&2; exit 1; }
        [[ $(cat "$WORK_DIR/version") == "$fixture_tag" ]]
        cmp "$TEST_ROOT/package/morphnet-server" "$WORK_DIR/morphnet-server"
        cmp "$REPO_ROOT/deploy/morphnet-server.service" "$WORK_DIR/morphnet-server.service"
        [[ -x "$WORK_DIR/morphnet-server" ]]
        if [[ "$2" == release-pinned ]]; then
          [[ $(wc -l < "$TEST_ROOT/fetch.calls") == 2 ]]
        else
          [[ $(wc -l < "$TEST_ROOT/fetch.calls") == 3 ]]
        fi;;
      *)
        [[ "$status" != 0 && ! -e "$BINARY" && ! -e "$UNIT" && ! -e "$WORK_DIR/version" ]]
        if [[ "$2" == checksum || "$2" == *checksum ]]; then
          grep -Fq 'checksum mismatch' "$TEST_ROOT/errors"
          [[ ! -e "$WORK_DIR/server-help" ]]
        fi;;
    esac;;
  *) printf 'unknown test\n' >&2; exit 1;;
esac

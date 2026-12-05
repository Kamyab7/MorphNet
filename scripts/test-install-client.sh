#!/usr/bin/env bash
# Disposable files, mocked service/package operations; never modifies the host.
set -euo pipefail
REPO_ROOT=$(cd "$(dirname "$0")/.." && pwd)
if [[ ${1:-} != --case ]]; then
  for name in arguments user stdin release-latest release-pinned release-arm64 release-logo invalid-icon checksum missing-checksum duplicate-checksum invalid-archive unavailable rejection install rerun rollback-new rollback-update rollback-incomplete readiness; do
    bash "$0" --case "$name"
    printf 'PASS client installer: %s\n' "$name"
  done
  exit
fi
source "$REPO_ROOT/scripts/install-client.sh"
TEST_ROOT=$(mktemp -d)
trap 'rm -rf -- "$TEST_ROOT"' EXIT
WORK_DIR="$TEST_ROOT/work"
CLIENT="$TEST_ROOT/bin/morphnet"
HELPER="$TEST_ROOT/libexec/morphnet-helper"
UNIT="$TEST_ROOT/systemd/morphnet-helper.service"
LAUNCHER="$TEST_ROOT/applications/morphnet.desktop"
ICON="$TEST_ROOT/pixmaps/morphnet.png"
SOCKET="$TEST_ROOT/helper.sock"
CLIENT_USER=$(id -un)
CLIENT_UID=$(id -u)
RELEASE_ARCH=amd64
mkdir -p "$WORK_DIR" "$(dirname "$CLIENT")" "$(dirname "$HELPER")" "$(dirname "$UNIT")" "$(dirname "$LAUNCHER")" "$(dirname "$ICON")"
printf 0 > "$TEST_ROOT/active"
printf 0 > "$TEST_ROOT/enabled"
printf 'new client\n' > "$WORK_DIR/morphnet"
printf 'new helper\n' > "$WORK_DIR/morphnet-helper"
cp "$REPO_ROOT/deploy/morphnet-helper.service" "$WORK_DIR/morphnet-helper.service"
cp "$REPO_ROOT/internal/desktop/assets/vpn-shield-transparent.png" "$WORK_DIR/morphnet.png"
render_files
# Ownership options are asserted, then omitted for unprivileged fixture files.
install() {
  [[ "$1 $2 $3 $4" == '-o root -g root' ]]
  shift 4
  command install "$@"
}
systemctl() {
  printf '%s\n' "$*" >> "$TEST_ROOT/service.calls"
  case "$1" in
    is-active) [[ $(cat "$TEST_ROOT/active") == 1 ]];;
    is-enabled) [[ $(cat "$TEST_ROOT/enabled") == 1 ]];;
    cat) [[ -f "$UNIT" ]];;
    stop) printf 0 > "$TEST_ROOT/active";;
    start)
      if [[ -f "$TEST_ROOT/fail-start" ]]; then rm "$TEST_ROOT/fail-start"; return 1; fi
      printf 1 > "$TEST_ROOT/active"
      rm -f "$SOCKET"
      python3 - "$SOCKET" <<'PY'
import os,socket,sys
s=socket.socket(socket.AF_UNIX); s.bind(sys.argv[1]); os.chmod(sys.argv[1],0o600); s.close()
PY
      ;;
    enable) printf 1 > "$TEST_ROOT/enabled";;
    disable) printf 0 > "$TEST_ROOT/enabled";;
    daemon-reload) :;;
    *) return 1;;
  esac
}
sleep() { :; }
old_install() {
  printf 'old client\n' > "$CLIENT"
  printf 'old helper\n' > "$HELPER"
  cp "$WORK_DIR/helper.service" "$UNIT"
  printf 'old launcher\n' > "$LAUNCHER"
  printf 'old icon\n' > "$ICON"
  chmod 0640 "$UNIT"
  printf 1 > "$TEST_ROOT/active"
  printf 1 > "$TEST_ROOT/enabled"
  cp -p "$CLIENT" "$TEST_ROOT/old.client"
  cp -p "$HELPER" "$TEST_ROOT/old.helper"
  cp -p "$UNIT" "$TEST_ROOT/old.unit"
  cp -p "$LAUNCHER" "$TEST_ROOT/old.launcher"
  cp -p "$ICON" "$TEST_ROOT/old.icon"
}
case "$2" in
  arguments)
    CLIENT_USER=desktopuser
    for arg in '--version master' '--version ../v1.0.0' '--version v1' '--repo ../MorphNet' '--user bad;name' '--unknown'; do
      if parse_args $arg >/dev/null 2>&1; then printf 'accepted invalid input: %s\n' "$arg" >&2; exit 1; fi
    done
    if parse_args --user >/dev/null 2>&1; then exit 1; fi
    parse_args --version v0.1.1-rc.1 --repo example/MorphNet --user desktopuser --dry-run
    [[ "$CLIENT_USER" == desktopuser && "$RELEASE_VERSION" == v0.1.1-rc.1 && "$RELEASE_REPO" == example/MorphNet && "$DRY_RUN" == 1 ]];;
  user)
    CLIENT_USER=root
    if resolve_user >/dev/null 2>&1; then exit 1; fi
    CLIENT_USER=morphnet-nonexistent-fixture-user
    if resolve_user >/dev/null 2>&1; then exit 1; fi
    id() { printf '1234\n'; }
    CLIENT_USER=desktopuser
    resolve_user
    [[ "$CLIENT_UID" == 1234 ]];;
  stdin)
    bash -s -- --help < "$REPO_ROOT/scripts/install-client.sh" > "$TEST_ROOT/help"
    grep -Fq 'Usage: sudo bash install-client.sh' "$TEST_ROOT/help"
    if bash -s -- --version master < "$REPO_ROOT/scripts/install-client.sh" > "$TEST_ROOT/errors" 2>&1; then exit 1; fi;;
  release-*|checksum|missing-checksum|duplicate-checksum|invalid-archive|invalid-icon|unavailable)
    fixture_tag=v0.1.1
    if [[ "$2" == release-pinned ]]; then fixture_tag=v0.1.1-rc.1; RELEASE_VERSION=$fixture_tag; fi
    [[ "$2" != release-arm64 ]] || RELEASE_ARCH=arm64
    fixture_asset="morphnet-desktop_${fixture_tag}_linux_${RELEASE_ARCH}.tar.gz"
    mkdir "$TEST_ROOT/package"
    printf 'desktop executable\n' > "$TEST_ROOT/package/morphnet"
    printf '#!/usr/bin/env bash\nprintf "  -uid int\\n"\n' > "$TEST_ROOT/package/morphnet-helper"
    cp "$REPO_ROOT/deploy/morphnet-helper.service" "$TEST_ROOT/package/morphnet-helper.service"
    if [[ "$2" == invalid-archive ]]; then
      rm "$TEST_ROOT/package/morphnet-helper"
      ln -s /etc/passwd "$TEST_ROOT/package/morphnet-helper"
    fi
    package_files=(morphnet morphnet-helper morphnet-helper.service)
    if [[ "$2" == release-logo ]]; then
      cp "$REPO_ROOT/internal/desktop/assets/vpn-shield-transparent.png" "$TEST_ROOT/package/morphnet.png"
      package_files+=(morphnet.png)
    elif [[ "$2" == invalid-icon ]]; then
      ln -s /etc/passwd "$TEST_ROOT/package/morphnet.png"
      package_files+=(morphnet.png)
    fi
    tar -czf "$TEST_ROOT/$fixture_asset" -C "$TEST_ROOT/package" "${package_files[@]}"
    (cd "$TEST_ROOT"; sha256sum "$fixture_asset") > "$TEST_ROOT/SHA256SUMS"
    case "$2" in
      checksum) printf 'corrupted\n' >> "$TEST_ROOT/$fixture_asset";;
      missing-checksum) printf '' > "$TEST_ROOT/SHA256SUMS";;
      duplicate-checksum) cp "$TEST_ROOT/SHA256SUMS" "$TEST_ROOT/duplicate"; cat "$TEST_ROOT/duplicate" >> "$TEST_ROOT/SHA256SUMS";;
    esac
    fetch() {
      printf '%s\n' "$1" >> "$TEST_ROOT/fetch.calls"
      case "$1" in
        "https://api.github.com/repos/$RELEASE_REPO/releases/latest")
          [[ "$RELEASE_VERSION" == latest ]] || return 1
          printf '{"tag_name":"%s"}\n' "$fixture_tag" > "$2";;
        "https://github.com/$RELEASE_REPO/releases/download/$fixture_tag/$fixture_asset")
          [[ "$TEST_CASE" != unavailable ]] || return 22
          cp "$TEST_ROOT/$fixture_asset" "$2";;
        "https://github.com/$RELEASE_REPO/releases/download/$fixture_tag/SHA256SUMS") cp "$TEST_ROOT/SHA256SUMS" "$2";;
        *) return 1;;
      esac
    }
    TEST_CASE=$2
    rm -f "$WORK_DIR/morphnet" "$WORK_DIR/morphnet-helper" "$WORK_DIR/morphnet.png"
    set +e
    (set -e; download_client) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    case "$2" in
      release-*)
        [[ "$status" == 0 ]] || { cat "$TEST_ROOT/errors" >&2; exit 1; }
        cmp "$TEST_ROOT/package/morphnet" "$WORK_DIR/morphnet"
        cmp "$TEST_ROOT/package/morphnet-helper" "$WORK_DIR/morphnet-helper"
        [[ -x "$WORK_DIR/morphnet" && -x "$WORK_DIR/morphnet-helper" ]]
        render_files
        if [[ "$2" == release-logo ]]; then
          cmp "$TEST_ROOT/package/morphnet.png" "$WORK_DIR/morphnet.png"
          grep -Fxq 'Icon=morphnet' "$WORK_DIR/morphnet.desktop"
        else
          [[ ! -e "$WORK_DIR/morphnet.png" ]]
          grep -Fxq 'Icon=network-vpn' "$WORK_DIR/morphnet.desktop"
        fi
        if [[ "$2" == release-pinned ]]; then
          [[ $(wc -l < "$TEST_ROOT/fetch.calls") == 2 ]]
        else
          [[ $(wc -l < "$TEST_ROOT/fetch.calls") == 3 ]]
        fi;;
      *)
        [[ "$status" != 0 && ! -e "$CLIENT" && ! -e "$HELPER" && ! -e "$WORK_DIR/helper-help" ]]
        if [[ "$2" == *checksum ]]; then grep -Fq 'checksum mismatch' "$TEST_ROOT/errors"; fi;;
    esac;;
  rejection)
    printf 'unmanaged\n' > "$UNIT"
    if check_existing_installation >/dev/null 2>&1; then exit 1; fi
    rm "$UNIT"
    ln -s /etc/passwd "$HELPER"
    if check_existing_installation >/dev/null 2>&1; then exit 1; fi
    rm "$HELPER"
    old_install
    CLIENT_UID=$((CLIENT_UID+1))
    if check_existing_installation >/dev/null 2>&1; then exit 1; fi;;
  install|rerun)
    [[ "$2" != rerun ]] || old_install
    check_existing_installation
    apply_installation
    [[ "$INSTALL_SUCCEEDED" == 1 && $(cat "$TEST_ROOT/active") == 1 && $(cat "$TEST_ROOT/enabled") == 1 ]]
    cmp "$WORK_DIR/morphnet" "$CLIENT"
    cmp "$WORK_DIR/morphnet-helper" "$HELPER"
    grep -Fxq "$MARKER" "$UNIT"
    grep -Fxq "ExecStart=/usr/local/libexec/morphnet-helper --uid $CLIENT_UID" "$UNIT"
    grep -Fxq "ExecStopPost=/usr/local/libexec/morphnet-helper --uid $CLIENT_UID --cleanup" "$UNIT"
    [[ $(stat -c %a "$CLIENT") == 755 && $(stat -c %a "$HELPER") == 755 && $(stat -c %a "$LAUNCHER") == 644 ]]
    grep -Fxq 'Exec=/usr/local/bin/morphnet' "$LAUNCHER"
    grep -Fxq 'Icon=morphnet' "$LAUNCHER"
    grep -Fxq 'StartupWMClass=morphnet' "$LAUNCHER"
    cmp "$WORK_DIR/morphnet.png" "$ICON"
    [[ $(stat -c %a "$ICON") == 644 ]];;
  rollback-new|rollback-update)
    [[ "$2" != rollback-update ]] || old_install
    touch "$TEST_ROOT/fail-start"
    set +e
    (
      set -e
      trap 'status=$?; if ((APPLY_STARTED && !INSTALL_SUCCEEDED)); then rollback; fi; exit "$status"' EXIT
      apply_installation
    ) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    [[ "$status" != 0 ]]
    if [[ "$2" == rollback-update ]]; then
      cmp "$TEST_ROOT/old.client" "$CLIENT"
      cmp "$TEST_ROOT/old.helper" "$HELPER"
      cmp "$TEST_ROOT/old.unit" "$UNIT"
      cmp "$TEST_ROOT/old.launcher" "$LAUNCHER"
      cmp "$TEST_ROOT/old.icon" "$ICON"
      [[ $(stat -c %a "$UNIT") == 640 && $(cat "$TEST_ROOT/active") == 1 && $(cat "$TEST_ROOT/enabled") == 1 ]]
    else
      [[ ! -e "$CLIENT" && ! -e "$HELPER" && ! -e "$UNIT" && ! -e "$LAUNCHER" && ! -e "$ICON" ]]
      [[ $(cat "$TEST_ROOT/active") == 0 && $(cat "$TEST_ROOT/enabled") == 0 ]]
    fi;;
  rollback-incomplete)
    old_install
    backup_file client "$CLIENT"; backup_file helper "$HELPER"; backup_file unit "$UNIT"; backup_file launcher "$LAUNCHER"; backup_file icon "$ICON"
    restore_file() { [[ "$1" != client ]] || return 1; cp -p "$WORK_DIR/$1.backup" "$2"; }
    APPLY_STARTED=1; WAS_ACTIVE=1; WAS_ENABLED=1
    set +e
    (set -e; trap finish EXIT; exit 1) > "$TEST_ROOT/output" 2> "$TEST_ROOT/errors"
    status=$?
    set -e
    [[ "$status" == 1 && -f "$WORK_DIR/client.backup" ]]
    cmp "$TEST_ROOT/old.unit" "$UNIT"
    grep -Fq 'backups retained' "$TEST_ROOT/errors";;
  readiness)
    systemctl start morphnet-helper.service
    verify_helper
    chmod 0666 "$SOCKET"
    if verify_helper; then exit 1; fi
    chmod 0600 "$SOCKET"
    CLIENT_UID=$((CLIENT_UID+1))
    if verify_helper; then exit 1; fi;;
  *) printf 'unknown test\n' >&2; exit 1;;
esac

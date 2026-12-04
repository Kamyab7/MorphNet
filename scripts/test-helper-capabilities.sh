#!/usr/bin/env bash
# Real helper startup under its exact capability bounding set. All /run writes
# occur in private user/mount/network namespaces; no host networking is changed.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ ${MORPHNET_CAPS_TEST_OUTER:-} != 1 ]]; then
  for tool in go unshare newuidmap newgidmap setpriv mount; do
    command -v "$tool" >/dev/null || { printf 'Missing test dependency: %s\n' "$tool" >&2; exit 1; }
  done
  [[ $(readlink -f /etc/resolv.conf) == /run/systemd/resolve/stub-resolv.conf ]] || {
    printf 'This startup test requires the supported systemd-resolved stub symlink.\n' >&2; exit 1;
  }
  scratch=$(mktemp -d /tmp/morphnet-helper-caps.XXXXXXXX)
  trap 'rm -rf -- "$scratch"' EXIT
  go build -o "$scratch/morphnet-helper" ./cmd/helper
  # Subordinate mappings allow a real ownership transfer to namespace UID 1.
  MORPHNET_CAPS_TEST_OUTER=1 MORPHNET_CAPS_TEST_BINARY="$scratch/morphnet-helper" \
    unshare --user --map-auto --map-root-user --mount --net "$0"
  exit
fi
mount --make-rprivate /
mount -t tmpfs tmpfs /run
mkdir -p /run/systemd/resolve
# Only the resolver-path preflight is exercised; no DNS settings are applied.
printf 'nameserver 127.0.0.53\n' > /run/systemd/resolve/stub-resolv.conf
child=
cleanup() {
  if [[ -n "$child" ]]; then kill "$child" 2>/dev/null || true; wait "$child" 2>/dev/null || true; fi
}
trap cleanup EXIT
umask 077
setpriv --bounding-set=-all,+net_admin,+chown,+dac_override --no-new-privs \
  "$MORPHNET_CAPS_TEST_BINARY" --uid 1 &
child=$!
for attempt in {1..100}; do
  if [[ -S /run/morphnet/helper.sock ]]; then
    actual=$(stat -c '%u:%a' /run/morphnet/helper.sock)
    if [[ "$actual" == 1:600 ]]; then
      kill -TERM "$child"
      wait "$child"
      child=
      [[ ! -e /run/morphnet/helper.sock ]]
      printf 'PASS: helper starts, authorizes socket UID/mode, and cleans up without CAP_FOWNER.\n'
      exit
    fi
  fi
  if ! kill -0 "$child" 2>/dev/null; then
    wait "$child" || true
    child=
    printf 'FAIL: helper exited before its authorized socket became ready.\n' >&2
    exit 1
  fi
  sleep .05
done
printf 'FAIL: helper socket startup timed out.\n' >&2
exit 1

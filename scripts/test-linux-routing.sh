#!/usr/bin/env bash
# No host routes, DNS, firewall or forwarding are changed. All mutations run
# inside a new user, mount and network namespace, including /run journals.
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ ${MORPHNET_NS_OUTER:-} != 1 ]]; then
  command -v unshare >/dev/null
  test -c /dev/net/tun
  test -x /usr/sbin/nft
  test_dir=$(mktemp -d)
  trap 'rm -rf "$test_dir"' EXIT
  go test -c -o "$test_dir/netroute.test" ./internal/netroute
  exec_status=0
  MORPHNET_NS_OUTER=1 MORPHNET_NS_DIR="$test_dir" unshare -Urnm "$0" || exec_status=$?
  exit "$exec_status"
fi
mount --make-rprivate /
mount -t tmpfs tmpfs /run
mkdir -p /run/morphnet
pids=()
cleanup() {
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  for ns in c1 c2 server internet; do
    while read -r pid; do test -z "$pid" || kill "$pid" 2>/dev/null || true; done < <(ip netns pids "$ns" 2>/dev/null || true)
    ip netns del "$ns" 2>/dev/null || true
  done
}
trap cleanup EXIT
for ns in c1 c2 server internet; do ip netns add "$ns"; ip -n "$ns" link set lo up; done
for n in 1 2; do
  ip link add "s$n" type veth peer name c
  ip link set "s$n" netns server
  ip link set c netns "c$n"
  subnet=$((n+1))
  ip -n server addr add "192.0.$subnet.1/24" dev "s$n"
  ip -n server link set "s$n" up
  ip -n server -6 addr add "2001:db8:$n::1/64" dev "s$n" nodad
  ip -n "c$n" addr add "192.0.$subnet.2/24" dev c
  ip -n "c$n" link set c up
  ip -n "c$n" route add default via "192.0.$subnet.1"
  ip -n "c$n" -6 addr add "2001:db8:$n::2/64" dev c nodad
  ip -n "c$n" -6 route add default via "2001:db8:$n::1"
done
ip link add se type veth peer name ie
ip link set se netns server
ip link set ie netns internet
ip -n server addr add 198.51.100.1/24 dev se
ip -n server link set se up
ip -n server route add default via 198.51.100.2
ip -n internet addr add 198.51.100.2/24 dev ie
ip -n internet addr add 1.1.1.1/32 dev lo
ip -n internet link set ie up
ip netns exec server sysctl -qw net.ipv4.ip_forward=1
ip netns exec server nft -f - <<'NFT'
table inet unrelated {
 chain keep { type filter hook forward priority 0; policy accept; }
}
NFT
ip netns exec internet env MORPHNET_NS_ROLE=internet "$MORPHNET_NS_DIR/netroute.test" -test.run '^TestNamespace$' >"$MORPHNET_NS_DIR/internet.log" 2>&1 &
pids+=("$!")
ip netns exec server env MORPHNET_NS_ROLE=server "$MORPHNET_NS_DIR/netroute.test" -test.run '^TestNamespace$' >"$MORPHNET_NS_DIR/server.log" 2>&1 &
pids+=("$!")
for attempt in {1..100}; do test -f "$MORPHNET_NS_DIR/invitation" && break; sleep .05; done
if ! test -f "$MORPHNET_NS_DIR/invitation"; then cat "$MORPHNET_NS_DIR/server.log"; exit 1; fi
client_pids=()
for n in 1 2; do
  # Give each client an independent helper socket, without changing the host /run.
  ip netns exec "c$n" unshare -m sh -c 'mount -t tmpfs tmpfs /run/morphnet; exec env MORPHNET_NS_ROLE=client MORPHNET_NS_CLIENT="$1" "$MORPHNET_NS_DIR/netroute.test" -test.v -test.run "^TestNamespace$"' sh "$n" >"$MORPHNET_NS_DIR/client$n.log" 2>&1 &
  client_pids+=("$!"); pids+=("$!")
done
status=0
for pid in "${client_pids[@]}"; do wait "$pid" || status=1; done
for n in 1 2; do cat "$MORPHNET_NS_DIR/client$n.log"; done
if ((status)); then cat "$MORPHNET_NS_DIR/server.log"; exit 1; fi
# An uncatchable server crash leaves only journaled firewall state. Recovery
# must remove it without touching the unrelated table, and be repeatable.
kill -KILL "${pids[1]}"
wait "${pids[1]}" 2>/dev/null || true
ip netns exec server env MORPHNET_NS_ROLE=server-cleanup "$MORPHNET_NS_DIR/netroute.test" -test.v -test.run '^TestNamespace$'
printf 'PASS: isolated TCP, UDP DNS, IPv6 blocking, endpoint exclusions, NAT, concurrent clients, rotation, revocation, rollback, SIGKILL recovery, helper/transport loss, uplink changes and preservation.\n'
printf 'DNS per-link API is a test fixture; validate real systemd-resolved in a disposable VM.\n'

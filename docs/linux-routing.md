# Linux internet routing

MorphNet can now route **IPv4 internet traffic** over its existing experimental
MorphWeft transport. IPv6 internet traffic is blocked for the connected device;
IPv6 server endpoints are still reachable through explicit uplink exceptions.
MorphWeft's wire format and packet interfaces are unchanged. This work does not
constitute independent cryptographic review or make MorphWeft production ready.

## Architecture and supported environment

The desktop stays unprivileged. A root-owned, non-setuid `morphnet-helper`
systemd service accepts one desktop user's connections on
`/run/morphnet/helper.sock`. Configure that numeric UID in the service. The
socket is mode 0600, owned by that UID, in a root-owned 0711 directory. Both
sides check Linux `SO_PEERCRED`; the service checks the configured UID and the
desktop checks UID 0. Membership in an arbitrary group is not authorization.
The authorized user is trusted to activate device-wide routing on this machine.
The protocol accepts only bounded, strictly decoded address/endpoint requests
and length-prefixed packets. There are no shell, path, command, firewall, or
interface-name RPCs. Packet injection is limited to the assigned IPv4 destination.
Do not make the executable setuid or run Wails as root.

The helper owns a **nonpersistent TUN**, `mn-client`, MTU 1280, with the grant's
IPv4 /32 and IPv6 /128. Its descriptor never leaves the helper. Packets cross
the authenticated local channel into the desktop's `PacketSession`. Closing
the desktop channel, transport loss, application shutdown, setup failure, or
helper shutdown stops bridging and rolls back configuration. A killed helper
loses its TUN automatically; systemd `ExecStopPost` recovers the remaining
journaled state before restarting. Cleanup errors retain the journal and fail
the helper so systemd can retry recovery. Run the provided service for this
crash-recovery behavior; a manually launched helper has no external supervisor.

Policy table **51889**, priority **10000** in both families, contains a full IPv4
route to TUN and an IPv6 unreachable default. Specific routes to the concrete
HTTPS and UDP server IPs use their original gateway and interface. Existing
main-table routes are never replaced. Conflicting reserved interfaces, tables,
and priorities 10000–10010 reject activation. The `morphnet_client` nftables
output chain allows loopback, the TUN, and pinned server IPs, then drops other
traffic. This prevents existing policy routes or device loss from silently
bypassing the tunnel during activation/rollback. Link-local IPv6 neighbor/router discovery is also allowed (hop limit 255), so
an IPv6 outer endpoint can retain its uplink neighbors. Exceptions cover the **whole
server IP**, not only its control/UDP ports. LAN access is blocked while active.
Other administrator firewall chains can still reject traffic.

The supported DNS integration is **systemd-resolved stub mode**:
`/etc/resolv.conf` must resolve to
`/run/systemd/resolve/stub-resolv.conf`. The helper fails on unsupported setups.
It configures DNS `1.1.1.1` and `9.9.9.9`, routing domain `~.`, and default-route
on the new TUN link using `resolvectl`. It reverts that link only; no existing
link DNS or resolver file is rewritten. DNS packets use the tunnel. Existing
more-specific split-DNS domains cannot send queries over an ordinary uplink
because of the output guard, and can fail while connected. This is a full-device
IPv4 mode, not split tunneling or a persistent always-on kill switch. Disconnect
restores normal networking. Existing applications' loopback proxies and local
services remain accessible and are outside the device-routing boundary.

Endpoints are resolved **before** routing activation, prefer IPv4, and are
pinned as literals in the local HTTPS dial target and initial/renewed UDP grant.
Certificate pinning remains unchanged. This avoids resolver changes making the
outer transport recurse into TUN. DNS changes take effect on the next connect.
Main-table uplink changes are checked every second; a change disconnects device
routing and requires reconnection rather than silently roaming. Grant renewal
keeps the same TUN, DNS, policy rules and assigned addresses. An endpoint or
lease change requires reconnection. There is no automatic uplink roaming.

The server uses `mn-server` (MTU 1280, `10.89.0.1/24`) and scoped nftables
forward/NAT rules in `morphnet_server`. IPv6 packets are not forwarded.
Only the chosen egress interface can forward client IPv4 traffic; traffic to
other clients and to the server's own services through TUN is dropped. Existing
firewalls are never flushed. Their policies must also permit this forwarding.
Return packets are mapped by destination address to an active control owner;
MorphWeft checks packet sources, readiness and destinations. Provisioning,
revocation and mapping changes are serialized. Rotation retains the lease map.
MorphNet marks its admitted conntrack flows with **0x4d4e0001** and removes only
marked, in-pool state before a new owner reuses an address and on server cleanup.
This prevents old NAT mappings being inherited by a new lease owner. Unmarked
and out-of-pool conntrack entries are untouched.

Reserve the default pools `10.89.0.0/24`, `fd53:4d4e:1::/64`, these interface/table
names, policy priorities and conntrack mark for MorphNet. The Linux adapter
currently supports only these pools and one active full-device client per
machine/network namespace. Concurrent clients are supported on separate hosts.
Root-owned write-ahead journals in `/run/morphnet` and `/run/morphnet-server`
record exact undo commands; they contain no grants or traffic keys. Journals
are replayed before startup, and again by systemd after abnormal exits. No
forwarding sysctl is changed or restored by the application.

## Build and install the client helper

Client requirements: Linux TUN support, iproute2, nftables, systemd-resolved in
stub mode, systemd, plus the desktop's GTK/WebKit dependencies. Build as your
normal user:

```bash
task build:helper
task build:client
id -u
```

The following are **administrator installation steps**. Review the unit and set
both `--uid` values to the desktop user's numeric UID before installation:

```bash
sudo install -D -o root -g root -m 0755 bin/morphnet-helper /usr/local/libexec/morphnet-helper
# Edit a copy of deploy/morphnet-helper.service with the correct UID.
sudo install -o root -g root -m 0644 deploy/morphnet-helper.service /etc/systemd/system/morphnet-helper.service
sudo systemctl daemon-reload
sudo systemctl enable --now morphnet-helper.service
```

Run `bin/morphnet` as the normal user. Paste the connection string and toggle
power. The status shows server connectivity separately from transport and
routing. Only **Device routing active · IPv6 blocked** and the active footer
mean routing setup has completed. A transport-only server still works for raw
packet development and explicitly reports no device routing. Payload upload/
download readings are real rates calculated from transport counter deltas.
The existing 360×500 window and browser-preview restrictions remain intact.

A local desktop and server in the **same network namespace** are not a useful
internet-VPN topology: the client's output guard also restricts that server's
egress. Use the isolated test below or two disposable VMs for local testing.
Never test by enabling both full-routing sides in your ordinary host namespace.

For a localhost development trial, use two disposable Linux VMs on the same
virtual network. On the server VM (example address `192.168.122.10`), enable
forwarding there and run the foreground command below with
`--advertise 192.168.122.10:8443 --udp-listen 192.168.122.10:8443` and the VM's
actual egress interface. Install the helper on the client VM, run its desktop
as the normal user, and paste the server VM's printed connection string. The
server VM needs outbound internet access; the client VM must reach both its
TCP and UDP port 8443. The rootless script provides a fully offline alternative.

## VM or VPS server

Requirements: Linux TUN, iproute2, nftables, IPv4 egress through the specified
interface, kernel conntrack/NAT support, and administrator-enabled
`net.ipv4.ip_forward=1`. The server executable needs root with `CAP_NET_ADMIN`;
the provided systemd unit bounds its capabilities and writable paths. It is
headless and needs no Wails dependencies. It does not configure cloud-provider
firewalls, TCP proxies, inbound port forwards, or IP forwarding for you.

Build as a normal user:

```bash
go build -o bin/morphnet-server ./cmd/server
```

In the **server VM/VPS only**, an administrator enables forwarding, allows
inbound **TCP 8443 and UDP 8443**, and permits forwarding from `mn-server` to the
chosen egress and established return traffic. TCP-only reverse proxies cannot
carry MorphWeft. Allow egress TCP/UDP and DNS; custom endpoint ports must match
both the OS and provider firewalls. Existing default-drop firewalls may need
additional administrator rules: MorphNet's accept rules cannot override a drop
in another nftables base chain. The application never flushes those rules.

For a foreground VM trial (replace the example addresses/interface):

```bash
sudo sysctl -w net.ipv4.ip_forward=1
sudo ./bin/morphnet-server --listen :8443 --advertise vpn.example.com:8443 \
  --udp-listen 203.0.113.10:8443 --routing --egress eth0 \
  --state-dir /var/lib/morphnet
```

Bind UDP to a concrete **local** IP on a multihomed server so replies use the
same source IP as the advertised endpoint. For a server behind NAT, bind its
local address and advertise the public forwarded endpoint. The HTTPS and UDP
advertised endpoints can differ using `--udp-advertise`. Startup must complete
TUN/NAT setup before printing the connection string. A missing privilege,
forwarding setting, egress interface or resource conflict fails startup.

For installation, edit every placeholder in `deploy/morphnet-server.service`:

```bash
sudo install -d -o root -g root -m 0700 /var/lib/morphnet
sudo install -o root -g root -m 0755 bin/morphnet-server /usr/local/bin/morphnet-server
sudo install -o root -g root -m 0644 deploy/morphnet-server.service /etc/systemd/system/morphnet-server.service
sudo systemctl daemon-reload
sudo systemctl enable --now morphnet-server.service
sudo cat /var/lib/morphnet/connection.txt
```

The service uses `--write-connection-file` to publish the intentionally exported
connection string atomically as mode 0600 in its private state directory. Its
stdout is disabled; cleanup cannot truncate the file. Sanitized startup/errors
go to the journal.
It does not send the connection credential to ordinary service logs. Keep the
private state directory and connection string secret. To persist forwarding
across boots, the administrator configures their distribution's sysctl setup;
MorphNet leaves the prior setting untouched at shutdown.

Manual recovery after stopping a manually launched process:

```bash
sudo /usr/local/libexec/morphnet-helper --uid YOUR_UID --cleanup
sudo /usr/local/bin/morphnet-server --cleanup-routing
```

Use these only on the machine that owned the resources. The commands take the
same exclusive locks as startup and use the root-owned journals. Do not remove
recovery journals while owned resources remain. Inspect sanitized errors with
`journalctl -u morphnet-helper -u morphnet-server`.

## Reproducible isolated verification

Run as your ordinary user, with user/network/mount namespaces enabled:

```bash
scripts/test-linux-routing.sh
# Also exercise IPv6 UDP server endpoints with IPv4 tunneled internet:
MORPHNET_NS_IPV6=1 scripts/test-linux-routing.sh
# Or: task test:routing
```

The script compiles a test binary, creates an outer user/mount/network
namespace, privately mounts `/run`, then creates two clients, a server and a
simulated internet namespace. It changes no host routes, DNS, forwarding,
firewall, or default network settings. All links, firewall rules and processes
are disposed with the namespaces, including on failure. No external internet
access is needed by the running test.

It checks real pinned HTTPS grants, encrypted UDP, bidirectional TCP over TUN,
server NAT, parallel client-specific responses, UDP DNS payloads, endpoint
exclusion routes, IPv6 unreachable policy, payload counters, renewal without
interface replacement, control revocation, per-stage setup failures, repeated
cleanup, SIGKILL recovery, helper/transport failure, uplink changes, and
preservation of unrelated routes/firewall. Unit tests cover strict helper
requests, bounds/framing, Unix peer identity, reserved privileges, recovery
journals, rollback failure, and conntrack ownership filtering.

**DNS limitation:** this rootless suite models the `resolvectl` per-link API;
it does not launch a real systemd-resolved daemon under its unmapped service
UID. It does exercise actual DNS UDP traffic over the encrypted tunnel. In a
disposable systemd VM, install the real helper and verify the following before,
during and after a desktop session:

```bash
resolvectl status
ip -4 rule; ip -6 rule
ip -4 route show table main
sudo nft list ruleset
# While connected:
resolvectl status mn-client
resolvectl query example.com
ip route get SERVER_LITERAL_IP
ip route get 1.1.1.1
ip -6 route get 2606:4700:4700::1111  # must fail
# A successful request must show the VPS IPv4, not the client IPv4:
curl -4 https://api.ipify.org
```

Observe DNS traffic on the VM's uplink (only encrypted MorphWeft packets should
carry internet DNS), test a different local UID cannot open the helper socket,
kill the helper/server, and verify systemd recovery and unrelated configuration
preservation. Repeat with an existing default-drop firewall, a real NetworkManager uplink change, and DHCP/SLAAC renewal. These VM/systemd/provider
checks are not claimed as executed by the rootless suite.

Other checks:

```bash
npm --prefix internal/desktop/frontend run build
go test ./...
go test -race ./...
go vet ./...
go build ./...
npm --prefix internal/desktop/frontend test
```

## Validation performed on 2026-12-04

Passed on this Linux development host: all Go tests, all Go race tests, Go vet,
frontend TypeScript checking/Vite build, native server/helper/Wails compilation,
and all nine Playwright browser tests (including both compact window sizes).
The isolated routing suite passed with IPv4 outer UDP, IPv6 outer UDP, and an
IPv4 outer run built with `GOFLAGS=-race`. Large TCP responses cross the actual
TUN/MorphWeft/NAT path in both concurrent clients.

The host's default routes, resolver configuration, firewall and forwarding were
not configured for this work. Real resolved per-link behavior, installation of
the systemd units, supervised restart on an actual VM, external VPS/provider
firewalls and live DHCP/SLAAC renewal remain the VM checks above. Static unit
verification identified the expected missing installed executable paths; the
binaries were built in the repository and were not installed into the host.
Go Task was unavailable; the underlying Go/npm/script commands were run directly.

## One-command server installer

For a fresh Ubuntu/Debian systemd server with a directly assigned public IPv4:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh | sudo bash
```

Review [the installer](../scripts/install-server.sh) before running it as root.
It supports Linux amd64/arm64, installs ca-certificates/curl/iproute2/nftables/
Python 3 without upgrading packages that are already installed. It resolves
the latest stable GitHub release once, downloads the Linux archive for the host
architecture and `SHA256SUMS` from that same release, and verifies the archive
before running the binary. The systemd unit is bundled with the matching server.
No Go toolchain, source build, desktop, Node, GTK, or WebKit is needed on the
server. A published tagged release must exist; there is no source-build fallback.

The public IPv4, UDP bind IPv4, and egress interface are inferred from a local
IPv4 route lookup. No third-party IP-lookup service is contacted. If the local
uplink address is private, use `--advertise YOUR_PUBLIC_IP_OR_HOSTNAME`; for a
multihomed server also set `--bind` and `--egress` explicitly. A custom port must
be between 1024 and 65535 because the unit does not grant low-port binding
capabilities. Use `--help` to see all options.

The installer owns `/usr/local/bin/morphnet-server`,
`/etc/systemd/system/morphnet-server.service` and
`/etc/sysctl.d/90-morphnet-forwarding.conf`. It enables forwarding, installs and
enables the service, and verifies that the loopback HTTPS certificate matches
the printed connection string and that the server reports OS routing available.
Credentials are never sent before the certificate pin is checked. The installer
creates the private state directory before starting systemd; the server writes
`connection.txt` itself using `--write-connection-file`, without systemd stdout
redirection. The private connection string is printed only after readiness; it also remains in
`/var/lib/morphnet/connection.txt`. Startup and dependency messages go to stderr.

Rerunning upgrades an installer-managed service while preserving
`/var/lib/morphnet/identity.json`. Downloads and checksum verification complete before the running
service is stopped. If deployment/startup fails, the installer restores previous
binary, unit and sysctl files, the live forwarding value, and prior service
activation/enablement. Dependencies and identity files are retained. If rollback itself fails, remaining
restoration steps are still attempted and backups are kept in the reported
private temporary directory for administrator recovery. Abrupt
machine failure or SIGKILL during the installer itself is outside its rollback
guarantee; the installed service's network cleanup still uses the existing
MorphNet journals and `ExecStopPost` recovery. An installer lock prevents
concurrent installer runs.

Existing unmanaged installation files, symlinks at managed file paths, and
active UFW/firewalld are refused. Their policies are left unchanged. Custom
nftables policies also remain in place and may require administrator forwarding
rules; see the manual setup section. The installer never flushes the firewall
or enables inbound rules in a cloud-provider account. On DigitalOcean, permit
TCP/UDP 8443 (or the chosen port) in the Cloud Firewall and allow outbound
internet traffic before connecting your desktop.

To inspect and preview without executing a streamed installer:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh -o install-server.sh
less install-server.sh
bash install-server.sh --dry-run --advertise vpn.example.com
sudo bash install-server.sh --advertise vpn.example.com
```

The default version is the latest stable published release. Pin a published
version (including an explicitly selected prerelease) with `--version`. For a
versioned installer as well, substitute the same release tag in both places:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/v0.1.0/scripts/install-server.sh | sudo bash -s -- --version v0.1.0
```

`--ref` is retained as an alias for `--version`; branches and commit SHAs are
no longer supported. Use `--repo OWNER/REPO` for a fork's releases. See the
[release workflow](../README.md#ci-and-github-releases) for publishing a version.

Check status or retrieve the connection string again:

```bash
sudo systemctl status morphnet-server
sudo journalctl -u morphnet-server -n 50
sudo cat /var/lib/morphnet/connection.txt
```

Run the installer regression suite without root or changes to host networking
(requires Bash, Python 3 and the OpenSSL command-line tool):

```bash
scripts/test-install-server.sh
```

It checks argument and endpoint rejection, preservation of unmanaged services,
fresh/repeated installation, failed-install/upgrade rollback, corrupt downloads,
and the actual TLS readiness probe (certificate pin, endpoint, routing flag and
credential redaction). Package/service/sysctl operations use temporary fixtures;
a real fresh-Droplet installation still requires an administrator-run server test.

### Recovering an older installer's `209/STDOUT` failure

On Ubuntu systemd 255, the old unit's
`StandardOutput=truncate:/var/lib/morphnet/connection.txt` is opened before
`StateDirectory=morphnet` is created. On a fresh machine this fails with
`Failed to set up standard output: No such file or directory`, before the Go
server starts. Its cleanup command encounters the same output setup failure.
The current installer creates the state directory explicitly, and the current
unit uses `StandardOutput=null` with application-managed private file output.

If an older published installer rolled back with that error, run on the server:

```bash
sudo install -d -o root -g root -m 0700 /var/lib/morphnet
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh | sudo bash
```

This also works around the missing directory with the older unit. Rerunning the
installer is necessary after rollback because it restores/removes the deployed
unit and binary. Do not remove `identity.json`; existing credentials are retained.

### Helper startup with restricted capabilities

The helper service grants `CAP_NET_ADMIN`, `CAP_CHOWN` and `CAP_DAC_OVERRIDE`.
It sets socket mode 0600 while the socket is still root-owned, then transfers
ownership to the configured desktop UID. It does not need `CAP_FOWNER`.
An older helper performed chown first, then chmod; under the provided service
sandbox this caused EPERM and a restart loop before the socket was available.
Rebuild/reinstall the helper executable and restart its service to upgrade;
the service capability bounding set does not need to be broadened.

The actual helper startup is covered by this isolated regression test:

```bash
scripts/test-helper-capabilities.sh
# Or: task test:helper
```

It requires subordinate UID/GID mappings, `newuidmap`, `newgidmap`, `unshare`,
`setpriv`, and the supported resolved stub symlink. It launches the helper with
exactly the service's capability set in private user, mount and network
namespaces, verifies the socket owner and mode, then checks graceful cleanup.
It never sends a routing request or modifies host routing, DNS or firewall.

## Browser administration

The server now also embeds an HTTPS dashboard on TCP 8444 with an independent
administrator login. See [dashboard setup, credentials and recovery](server-dashboard.md).
The installer preserves existing VPN strings and manages a private GORM/SQLite
database alongside the VPN identity. Allow TCP 8444 separately from the VPN ports.

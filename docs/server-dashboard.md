# Server dashboard

MorphNet serves its administrator dashboard at **https://YOUR_SERVER:8444**.
The VPN continues to use TCP and UDP 8443. Allow inbound **TCP 8444** in the
server/provider firewall to access the dashboard. The dashboard uses its own
self-signed certificate, so the first browser visit requires accepting a
certificate warning. Verify its SHA-256 fingerprint on the server before trusting
it; it is recorded in the root-only `/var/lib/morphnet/server-runtime.json`.
The dashboard certificate is separate from the desktop client's pinned VPN identity.

## First login and recovery

The installer creates username **admin** and a unique random password, then
prints the URL and initial login after readiness succeeds. The initial password
also remains in the private file `/var/lib/morphnet/admin-bootstrap.txt` until
changed in **Settings → Administrator password**. Upgrading or rerunning the
installer preserves the account and password. Password changes require the
current password and sign out every administrator session.

For a forgotten password, run locally on the server:

```bash
sudo /usr/local/bin/morphnet-server --state-dir /var/lib/morphnet --reset-admin-password
```

This generates and prints a replacement password and invalidates administrator
sessions. It does not change VPN credentials. Administrator sessions expire after
30 minutes idle or 24 hours total. Login attempts are limited per source IP;
forwarded client-IP headers are not trusted.

## Pages

- **Overview:** control-service status, UDP transport status, IPv4 routing/NAT
  readiness, established tunnels, uptime, version, live rates and lifetime totals.
  Server readiness does not prove a client's internet connectivity.
- **Devices:** credential activity, separate concurrent sessions, assigned VPN
  addresses, last activity, usage, disconnect actions and recent connection history.
- **Access:** create a named credential with optional expiry; copy its connection
  string or scan its QR code. Strings are displayed only when created or rotated.
  Lost strings must be rotated. Rotation disconnects current sessions. Revocation
  disconnects sessions and prevents reconnection.
- **Traffic:** aggregate or per-device hour/day/week/month charts. Upload means
  client-to-internet; download means internet-to-client. Only tunnel payload is
  counted, excluding protocol/control overhead. Live data refreshes every five
  seconds. Failed collection shows a stale-data notice.
- **Events:** filter connection, authentication, access, routing, administrator and
  server events; download diagnostics without passwords, bearer tokens, private
  keys, packet contents or browsing history. Repeated failed VPN authentication
  is summarized at most once every five seconds.
- **Settings:** administrator password, server name, history retention and pending
  network changes. Network settings take effect only after **Apply and restart**.

A device is a named credential, not an attested physical machine. Reusing the same
string on two machines creates two sessions attributed to the same device.
Disconnecting one session allows that credential to reconnect; revoke access to
prevent reconnection. Upgrades preserve the existing string as **Legacy shared
access**. Create individual credentials before disabling it. Legacy access cannot
be rotated through the dashboard; individual credentials can.

## Network changes and rollback

The database stores active and pending network configuration. Saving changes to
ports, advertised endpoints or the egress interface stages them. Applying shows
an explicit confirmation with the new dashboard URL, disconnects clients and
restarts the server internally. Listener/TUN/NAT startup failures automatically
restore the previous configuration. This checks local readiness; it cannot detect
a provider firewall blocking the new port or an incorrectly advertised public IP.
Keep SSH access while changing these values.

Existing connection strings include their advertised VPN endpoint. If you change
that endpoint, rotate and redistribute individual credentials so clients know the
new address. The dashboard certificate is regenerated when its hostname/IP changes,
which may require accepting its certificate again.

The installer seeds network settings only on the first installation. Subsequent
upgrades preserve dashboard settings. Explicit installer network options override
the corresponding saved fields once; unspecified fields are preserved.
For manual recovery, stop the service and explicitly override the required fields:

```bash
sudo systemctl stop morphnet-server
sudo /usr/local/bin/morphnet-server --state-dir /var/lib/morphnet \
  --configure-network --override-settings \
  --listen :8443 --advertise vpn.example.com:8443 \
  --udp-listen 203.0.113.10:8443 --udp-advertise vpn.example.com:8443 \
  --dashboard-listen :8444 --routing --egress eth0
sudo systemctl start morphnet-server
```

Use the actual addresses and interface. Manual server flags seed a new database;
existing network settings take precedence unless `--override-settings` is supplied.
An empty `--dashboard-listen` disables the browser listener when explicitly
configured through the CLI; the browser Settings page requires a dashboard address.

## Storage and upgrades

GORM and SQLite store management data in `/var/lib/morphnet/dashboard.db`, with
foreign keys, WAL journaling, bounded busy waits and a single database connection.
The state directory is mode 0700 and private files are mode 0600. The VPN identity
remains in `identity.json`; independent device tokens are stored as hashes.

Defaults retain minute-level traffic for 30 days, daily aggregates for one year,
and events/closed connections for 30 days. Hourly pruning respects Settings;
lifetime device byte totals remain. Sampling and database writes happen outside
packet-processing paths. Graceful disconnects flush session totals; an abrupt
process or host crash can lose activity since the last five-second sample.

Schema changes use numbered migrations with a private SQLite snapshot before
migration. The installer stops the previous service and uses SQLite's backup API
before updating. Failed upgrades restore the previous database with the previous
binary, unit and runtime metadata. Do not copy a running `.db` without its WAL;
stop the service or use SQLite's backup API. Identity and newly issued first-install
credentials are retained after a failed fresh installation. Newer database schemas
are rejected by older dashboard binaries rather than silently modified.

## Development and validation

```bash
npm --prefix internal/dashboard/frontend ci
npm --prefix internal/dashboard/frontend run build
go run ./cmd/server --listen 127.0.0.1:8443 --dashboard-listen 127.0.0.1:8444
```

Read the generated bootstrap file in your user-config `MorphNet/server` directory.
The standalone dashboard frontend is React/TypeScript with Vite; its built assets,
font and shield are embedded in the Go binary. Server builds require CGO and a C
compiler because the official GORM SQLite driver uses go-sqlite3. Published server
archives statically link SQLite and libc, use Go's DNS resolver, and disable SQLite
extension loading, so a separate SQLite library or C compiler is not needed on the
VPS. Both Linux amd64 and arm64 native CI jobs build the dashboard and release.

```bash
go test -race ./...
go vet ./...
npm --prefix internal/dashboard/frontend test
scripts/test-install-server.sh
scripts/test-linux-routing.sh
```

Browser tests launch a temporary real HTTPS, transport-only server on loopback
18443/18444. They do not configure host routing or firewall rules. A fresh VPS
installation, real provider firewall access, and supervised systemd recovery still
need verification on a disposable deployment.

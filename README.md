# MorphNet

A small desktop control client and headless server with a shared internal Go interface for custom VPN protocols.

**MorphWeft v1 provides an experimental encrypted UDP packet transport. Linux device routing now supports IPv4 internet traffic through TUN, scoped server NAT, and an authenticated privileged helper; IPv6 internet traffic is explicitly blocked while connected. Independent security review is still required. See the [Linux routing setup and isolated tests](docs/linux-routing.md).**

## Install a VPN server with one command

On a fresh **Ubuntu/Debian server with systemd** (including a DigitalOcean Ubuntu
Droplet), allow inbound **TCP and UDP 8443** in the provider's cloud firewall,
then copy and paste:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh | sudo bash
```

The installer detects the server's public IPv4 and internet interface, installs
runtime dependencies, downloads the latest stable GitHub release for the host
architecture, verifies its SHA-256 checksum, installs/enables its systemd service,
and enables persistent IPv4 forwarding.
It prints the private `morphnet://…` connection string when the routing server
passes a pinned HTTPS readiness check. Paste it into your Linux desktop app;
the desktop also needs its [privileged helper](docs/linux-routing.md#build-and-install-the-client-helper).

The command supports amd64/arm64 and needs `curl` plus root/sudo access. It does
not require Go or Node to be installed beforehand. Keep outbound internet
access enabled. A provider/cloud firewall cannot be configured from this
installer. Existing credentials are retained on reruns; service deployment and
forwarding changes are rolled back if startup fails. Installed dependency
packages are retained. The installer refuses unmanaged MorphNet installation
files and active UFW/firewalld; use the [manual server setup](docs/linux-routing.md#vm-or-vps-server)
for those environments.

For a server behind NAT or a custom hostname, supply the public endpoint:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh | sudo bash -s -- --advertise vpn.example.com
```

Use `--bind LOCAL_IPV4`, `--egress INTERFACE`, or `--port 8443` to override network
detection. `--dry-run` previews the configuration without installing or changing
anything (requires existing `iproute2` and Python 3). The full installer is
[available for inspection](scripts/install-server.sh). See the [installer details](docs/linux-routing.md#one-command-server-installer)
for updates, version pinning, and checks.

## CI and GitHub releases

Pull requests targeting `master` and pushes to `master` run
[CI](.github/workflows/ci.yml) on Ubuntu 24.04 amd64 and arm64: frontend
TypeScript/Vite build, Go vet and race tests, installer/rollback fixtures,
Playwright Chromium tests, and native server/helper/desktop release builds.
Make both `Build and test (amd64)` and `Build and test (arm64)` jobs required
in the GitHub branch protection/ruleset for `master` to prevent merging failures.

Push a version tag after these workflows have reached the repository:

```bash
git tag v0.1.0
git push origin v0.1.0
```

The [release workflow](.github/workflows/release.yml) runs the same CI checks
before publishing a GitHub Release with generated notes, `SHA256SUMS`, standalone
`install-server.sh` / `install-client.sh` scripts, and
these archives for each of `amd64` and `arm64`:

- `morphnet-server_v0.1.0_linux_ARCH.tar.gz`: static server, systemd unit, license.
- `morphnet-desktop_v0.1.0_linux_ARCH.tar.gz`: desktop app, static privileged helper,
  helper unit template, installation instructions, license. The desktop needs
  GTK4 and WebKitGTK 6.0 on the target machine; install/configure the helper
  separately as described in the included instructions.

Tags use `vMAJOR.MINOR.PATCH`, optionally followed by a prerelease suffix such
as `v0.2.0-rc.1`. Prereleases are marked on GitHub and excluded from the
installer's default latest stable selection. Publishing uses the automatic
`GITHUB_TOKEN` with `contents: write` for the publish job; no personal token is
needed. A draft holds the assets until upload completes. Existing releases
are not overwritten; a failed publish may leave a draft to inspect/remove
before rerunning the job.

The server installer uses published binaries and never compiles on the server.
A first successful tagged release is required before using it. To pin a release:

```bash
curl -fsSL https://raw.githubusercontent.com/Kamyab7/MorphNet/master/scripts/install-server.sh | sudo bash -s -- --version v0.1.0
```

Use `--repo OWNER/REPO` to install releases published by a fork. `--ref` remains
an alias for a release version; branches and commit SHAs are no longer supported.
Checksums verify the archive against the manifest downloaded from the same
GitHub release over HTTPS.

## Project structure

```text
cmd/
  server/main.go          Headless server entry point
  client/main.go          Desktop client entry point
  helper/main.go          Linux privileged device helper
internal/
  protocol/               Protocol interfaces, registry, and morphweft/ transport
  connection/             Connection-string encoding and validation
  control/                HTTPS server, client, identity, and sessions
  netroute/               Linux TUN, policy routes, DNS, helper, NAT and recovery
  desktop/
    app.go                Wails application setup
    service.go            Go methods exposed to the UI
    assets.go             Embeds frontend/dist after the frontend build
    frontend/             React/TypeScript UI and npm tooling
go.mod                    One Go module for the entire project
Taskfile.yml              Server, client, build, and check commands
bin/                      Ignored build output
```

Keep `cmd/` entry points focused on starting an application. Shared implementation and fork-specific protocols belong under `internal/`. After building the frontend, `go run ./cmd/client` launches the desktop client directly.

With [Go Task](https://taskfile.dev/) installed, `task run` starts the server, `task run:client` starts the desktop app, and `task build` builds both executables under `bin/`. Use `task build:server` or `task build:client` to build one application. Desktop tasks install frontend dependencies; `task test` and `task vet` prepare embedded assets before checking all Go packages.

| Task                 | Purpose                                                                      |
| -------------------- | ---------------------------------------------------------------------------- |
| `task test:server`   | Test the server and shared logic without frontend or GTK/WebKit dependencies |
| `task test:race`     | Run all Go tests with race detection                                         |
| `task test:installer` | Check server/client installers, readiness and rollback using fixtures |
| `task test:frontend` | Run the Playwright browser suite                                             |
| `task check`         | Run vet, race tests, and browser tests                                       |
| `task frontend:dev`  | Start the browser UI preview                                                 |

Before the first browser test, run `npx playwright install chromium` inside `internal/desktop/frontend` after installing frontend dependencies. Pass test flags after `--`, for example `task test:server -- -race` or `task test:frontend -- --headed`.

## Development container

For a ready-to-use Go, Node, GTK/WebKit, and browser-test environment, reopen the project in its [development container](.devcontainer/README.md). It includes a browser-accessible desktop on forwarded port 6080 for running the native Wails app.

## Start a server

Requires Go 1.26.8+. From the repository root:

```bash
go run ./cmd/server
```

The server immediately listens on `127.0.0.1:8443` over HTTPS and starts MorphWeft UDP on the same host/port. It prints a `morphnet://v1/…` connection string to stdout. Startup information and errors go to stderr. Press Ctrl+C to shut down gracefully.

For a public Linux VPS:

```bash
go run ./cmd/server --listen :8443 --advertise vpn.example.com:8443
```

Replace `vpn.example.com` with your VPS hostname or public IP, and allow inbound **TCP and UDP 8443** in the VPS firewall and hosting provider's security rules. The advertised address must be reachable from the client. Binding a wildcard address requires `--advertise`; there is no external IP lookup, NAT traversal, or automatic firewall modification.

Build a standalone server with `go build -o bin/morphnet-server ./cmd/server`. No administrator access, TUN device, certificate authority, or external service is needed for the control connection or raw UDP transport. Full-device routing additionally requires the privileged Linux setup in the [routing guide](docs/linux-routing.md). Use `--udp-listen` / `--udp-advertise` if the UDP endpoint differs from HTTPS. A TCP-only proxy or port forward cannot carry MorphWeft data.

### Server identity and connection strings

On first startup, MorphNet generates an ECDSA self-signed TLS certificate, a random server ID, and a 256-bit bearer token. They persist in `identity.json` under `$XDG_CONFIG_HOME/MorphNet/server` (normally `~/.config/MorphNet/server` on Linux). Use `--state-dir /your/private/directory` to override it. The directory is mode `0700`; the file is mode `0600`. Corrupt or expired identities cause startup to fail rather than silently replacing credentials. Concurrent first starts publish a single complete identity atomically.

The connection string includes the endpoint, certificate SHA-256 pin, and bearer token. Treat it as a password: anyone holding it can create control sessions. Share it through a trusted channel. It is encoded, **not encrypted**. Certificate pinning verifies the exact server certificate and its validity dates without trusting a public CA. TLS 1.3 is required; the client follows neither redirects nor environment-configured proxies.

For supervised runs, `--write-connection-file` writes the connection string to
`connection.txt` inside the private state directory instead of stdout. The
provided service uses this mode so startup and cleanup never log or truncate
the connection credential through systemd output redirection.

Credentials survive restarts. To revoke all existing strings, stop the server, remove its private `identity.json`, and restart; distribute the newly printed string. This changes both the certificate and token. All clients currently share one server credential; there is no per-user provisioning in this version. Back up the private identity if the same strings must survive a move.

## Connect the desktop app

Install the prebuilt Linux client from a release on Ubuntu 24.04+ / Debian 13+:

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-client.sh | sudo bash
morphnet
```

The installer downloads a checksum-verified desktop/helper pair, installs
runtime dependencies and an app-menu launcher, and configures the privileged
helper for the user invoking sudo. Run `morphnet` without sudo afterward.
It requires systemd-resolved already running in stub mode. See the
[client installation guide](docs/release-desktop.md) for requirements, pinned
versions, upgrades, and manual installation. Installer release assets are
available starting with v0.1.1.

Follow the [desktop setup guide](internal/desktop/README.md) to install Linux GTK/WebKit dependencies. From the repository root:

```bash
cd internal/desktop/frontend
npm ci
npm run desktop:dev
```

Paste the server's full connection string into the input and click the power button. The app separately shows **Connected to server** and **Raw transport ready · No device routing** after UDP activation. UDP activation failure or loss is reported independently while a healthy control connection remains available. The imported endpoint appears below the input. Click again to disconnect. Closing the app rolls back device configuration, closes the transport, and deletes its control session when reachable. With routing active, upload/download show rates from actual transport payload counters. Transport-only mode still reports no device routing.

For full-device Linux routing, install the helper and start the remote server with `--routing --egress INTERFACE` as described in the [Linux guide](docs/linux-routing.md). Routing success is reported only after device, routes, DNS and bridging are ready; errors roll back setup. IPv6 internet is blocked.

The client refreshes its session every 10 seconds. An unsuccessful refresh clears connected state. Inactive sessions expire after 60 seconds; expiry is enforced on access and pruned periodically. Deleting or expiring a control session also revokes its tunnel grants. Restarting the server clears all sessions and generates fresh traffic keys on subsequent grants. Imported credentials remain in process memory only and are not saved to local storage or a config file.

Browser preview (`npm run dev`) renders the compact UI but explicitly requires the desktop app for networking. The server does not expose a UI.

## Implement your own protocol

The `internal/protocol` package defines:

```go
type Factory interface {
    ID() string
    NewClient() Client
    NewServer() Server
}

type Client interface {
    Connect(context.Context, json.RawMessage) (Session, error)
}

type Server interface {
    Start(context.Context, json.RawMessage) (Session, error)
}

type Session interface {
    Close() error
    Stats() Stats
}
```

`Stats` contains `UploadedBytes` and `DownloadedBytes` payload counters. A session must support concurrent `Stats` and idempotent `Close`; canceling the startup context must release its resources. Configuration is opaque JSON: your implementation validates it and owns its encryption, transport, TUN setup, routing, and privileges. Factory IDs are stable wire-version identifiers such as `my-protocol-v1`; duplicate or invalid IDs are rejected. The zero-value registry is usable and safe for concurrent access.

Implement both sides in a Go package, then register its factory in the registries in `cmd/server/main.go` and `internal/desktop/app.go` before building. For example, after importing your own implementation:

```go
if err := registry.Register(myprotocol.Factory{}); err != nil {
    log.Fatal(err)
}
```

The server and desktop register `morphweft-v1` by default. The server starts its UDP session and attaches it with `control.Server.AttachProtocol`; the desktop selects a mutually registered protocol, obtains its private JSON configuration over pinned HTTPS, and calls its client `Connect`. A running server session can implement `protocol.Provisioner` to issue and revoke configurations. Monitored sessions report data-plane failure separately from the control connection, and renewal interfaces carry fresh grants and server soft-limit hints.

The [MorphWeft specification and raw packet APIs](internal/protocol/morphweft/SPEC.md) document diagonal weaving, authenticated records, source validation, replay protection, resource limits, activation, renewal, and measured overhead. Implementations expose `morphweft.PacketSession` / `PacketServer` to exchange raw IP packets; the Linux `internal/netroute` adapter connects these to TUN without changing the protocol wire format. `vpnAvailable` is true only on a server started with OS routing enabled. The desktop tracks its own `routing` state independently; transport readiness alone does not mean device routing is active. Your fork can replace MorphWeft by registering another implementation on both sides; no external library distribution or runtime plugin loader is required.

The `internal/connection` package provides strict `Encode`, `Parse`, and `Profile.Validate` APIs. Profile formatting redacts credentials; explicitly encoding or serializing credentials is reserved for intentional sharing. There is one Go module at the repository root. This project is intended to be forked and customized; implementation packages are under `internal/`, rather than published as a library.

## Control API

Every endpoint requires `Authorization: Bearer <token>` over pinned HTTPS. Responses are JSON with `Cache-Control: no-store`; successful DELETE returns no content.

| Method | Path                        | Behavior                                                                                                |
| ------ | --------------------------- | ------------------------------------------------------------------------------------------------------- |
| GET    | `/v1/info`                  | Server ID/name, registered protocol IDs, and OS-adapter `vpnAvailable` readiness                                      |
| POST   | `/v1/sessions`              | Empty body; creates a random control session and returns server info, expiry, and zero traffic counters |
| GET    | `/v1/sessions/{id}`         | Refreshes an unexpired session and includes optional `renewProtocols` hints                             |
| POST   | `/v1/sessions/{id}/tunnels` | `{"protocol":"morphweft-v1"}`; returns a private, in-memory UDP grant                                   |
| DELETE | `/v1/sessions/{id}`         | Removes a session                                                                                       |

Responses use 401 for failed authentication, 404 for missing/expired sessions, 400 for invalid POST bodies, and 503 when the 1,024-session limit is reached or a tunnel protocol cannot be provisioned. The Go client treats deletion of an already missing session as successful. Control requests have timeouts and bounded response sizes; credentials are not included in error messages.

## Validation

All Go packages use the root module. Build the frontend before testing, vetting, or building the desktop package, because its generated assets are embedded:

```bash
npm --prefix internal/desktop/frontend ci
npm --prefix internal/desktop/frontend run build
go test -race ./...
go vet ./...
go build ./...
```

Building only the server does not require the frontend, GTK/WebKit, or CGO:

```bash
CGO_ENABLED=0 go build -o bin/morphnet-server ./cmd/server
```

Frontend:

```bash
cd internal/desktop/frontend
npm ci
npm run build
npx playwright install chromium
npm test
```

Tests cover parsing and redaction, pinned TLS and token failures, identity persistence/concurrent creation, session expiry and limits, cancellation/shutdown, protocol registry/lifecycle behavior, desktop status transitions, browser-only restrictions, keyboard access, and compact layouts. Go backend tests use real pinned HTTPS and UDP connections, with a fault-injection relay for loss, duplication, and reordering; browser tests use a mock Wails binding to exercise UI states. The MorphWeft specification includes fuzz and benchmark commands.

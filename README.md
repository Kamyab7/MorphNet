# MorphNet

A small desktop control client and headless server with a shared internal Go interface for custom VPN protocols.

**This version establishes an authenticated server connection only. No VPN protocol is included, no device traffic is routed, and the client reports zero VPN traffic.**

## Project structure

```text
cmd/
  server/main.go          Headless server entry point
  client/main.go          Desktop client entry point
internal/
  protocol/               Protocol interfaces and registry
  connection/             Connection-string encoding and validation
  control/                HTTPS server, client, identity, and sessions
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

| Task | Purpose |
| --- | --- |
| `task test:server` | Test the server and shared logic without frontend or GTK/WebKit dependencies |
| `task test:race` | Run all Go tests with race detection |
| `task test:frontend` | Run the Playwright browser suite |
| `task check` | Run vet, race tests, and browser tests |
| `task frontend:dev` | Start the browser UI preview |

Before the first browser test, run `npx playwright install chromium` inside `internal/desktop/frontend` after installing frontend dependencies. Pass test flags after `--`, for example `task test:server -- -race` or `task test:frontend -- --headed`.

## Development container

For a ready-to-use Go, Node, GTK/WebKit, and browser-test environment, reopen the project in its [development container](.devcontainer/README.md). It includes a browser-accessible desktop on forwarded port 6080 for running the native Wails app.

## Start a server

Requires Go 1.26.8+. From the repository root:

```bash
go run ./cmd/server
```

The server immediately listens on `127.0.0.1:8443` and prints a `morphnet://v1/…` connection string to stdout. Startup information and errors go to stderr. Press Ctrl+C to shut down gracefully.

For a public Linux VPS:

```bash
go run ./cmd/server --listen :8443 --advertise vpn.example.com:8443
```

Replace `vpn.example.com` with your VPS hostname or public IP, and allow inbound **TCP 8443** in the VPS firewall and hosting provider's security rules. The advertised address must be reachable from the client. Binding a wildcard address requires `--advertise`; there is no external IP lookup, NAT traversal, or automatic firewall modification.

Build a standalone server with `go build -o bin/morphnet-server ./cmd/server`. No administrator access, TUN device, certificate authority, or external service is needed for the control connection.

### Server identity and connection strings

On first startup, MorphNet generates an ECDSA self-signed TLS certificate, a random server ID, and a 256-bit bearer token. They persist in `identity.json` under `$XDG_CONFIG_HOME/MorphNet/server` (normally `~/.config/MorphNet/server` on Linux). Use `--state-dir /your/private/directory` to override it. The directory is mode `0700`; the file is mode `0600`. Corrupt or expired identities cause startup to fail rather than silently replacing credentials. Concurrent first starts publish a single complete identity atomically.

The connection string includes the endpoint, certificate SHA-256 pin, and bearer token. Treat it as a password: anyone holding it can create control sessions. Share it through a trusted channel. It is encoded, **not encrypted**. Certificate pinning verifies the exact server certificate and its validity dates without trusting a public CA. TLS 1.3 is required; the client follows neither redirects nor environment-configured proxies.

Credentials survive restarts. To revoke all existing strings, stop the server, remove its private `identity.json`, and restart; distribute the newly printed string. This changes both the certificate and token. All clients currently share one server credential; there is no per-user provisioning in this version. Back up the private identity if the same strings must survive a move.

## Connect the desktop app

Follow the [desktop setup guide](internal/desktop/README.md) to install Linux GTK/WebKit dependencies. From the repository root:

```bash
cd internal/desktop/frontend
npm ci
npm run desktop:dev
```

Paste the server's full connection string into the input and click the power button. The app shows **Connected to server** and **No VPN protocol configured**. The imported endpoint appears below the input. Click again to disconnect. Closing the app also deletes its session when reachable.

The client refreshes its session every 10 seconds. An unsuccessful refresh clears connected state. Inactive sessions expire after 60 seconds; expiry is enforced on access and pruned periodically. Restarting the server clears all sessions. Imported credentials remain in process memory only and are not saved to local storage or a config file.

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

The server advertises registered IDs; the desktop service identifies those registered on both sides. **Registration is discovery, not activation.** The current control session never automatically invokes a custom protocol or reports an active VPN. When adding an actual protocol, the integrating application must supply its JSON configuration, call the factory's `NewServer().Start(...)` / `NewClient().Connect(...)`, own their contexts and sessions, and wire that lifecycle to the control client. No generic protocol-configuration exchange or VPN activation endpoint is shipped yet. The test-only fake in `internal/protocol/protocol_test.go` demonstrates the interface without shipping a built-in tunnel.

The `internal/connection` package provides strict `Encode`, `Parse`, and `Profile.Validate` APIs. Profile formatting redacts credentials; explicitly encoding or serializing credentials is reserved for intentional sharing. There is one Go module at the repository root. This project is intended to be forked and customized; implementation packages are under `internal/`, rather than published as a library.

## Control API

Every endpoint requires `Authorization: Bearer <token>` over pinned HTTPS. Responses are JSON with `Cache-Control: no-store`; successful DELETE returns no content.

| Method | Path | Behavior |
| --- | --- | --- |
| GET | `/v1/info` | Server ID/name, registered protocol IDs, and `vpnAvailable: false` |
| POST | `/v1/sessions` | Empty body; creates a random control session and returns server info, expiry, and zero traffic counters |
| GET | `/v1/sessions/{id}` | Refreshes an unexpired session for another 60 seconds |
| DELETE | `/v1/sessions/{id}` | Removes a session |

Responses use 401 for failed authentication, 404 for missing/expired sessions, 400 for invalid POST bodies, and 503 when the 1,024-session limit is reached. The Go client treats deletion of an already missing session as successful. Control requests have timeouts and bounded response sizes; credentials are not included in error messages.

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

Tests cover parsing and redaction, pinned TLS and token failures, identity persistence/concurrent creation, session expiry and limits, cancellation/shutdown, protocol registry/lifecycle behavior, desktop status transitions, browser-only restrictions, keyboard access, and compact layouts. Go backend tests use real HTTPS connections; browser tests use a mock Wails binding to exercise UI states.

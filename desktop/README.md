# MorphNet Desktop

A compact Linux desktop control client built with Wails v3, React, and TypeScript. Window: 360 × 500, minimum 320 × 480. The root Go module provides the shared connection-string, control-client, and custom protocol packages.

## Run

Requires Go 1.26.8+, Node.js 22.12+, npm, and native platform dependencies.

On Ubuntu 24.04+ / Debian 13+, install these once:

```bash
sudo apt update
sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev
```

Start the server in a separate terminal, from the repository root:

```bash
go run ./cmd
```

It prints a `morphnet://v1/…` connection string. Then launch the desktop app:

```bash
cd desktop/frontend
npm ci
npm run desktop:dev
```

Paste the connection string and click the power button. The status shows Connecting, Connected to server, or a connection error. A connected server is **not an active VPN**: no protocol ships with this version, no traffic is routed, and download/upload remain zero. Click again to disconnect; closing the app cleans up the control session. The connection string is masked in the UI and kept in memory only. Importing it does not persist credentials across restarts.

For remote Linux servers, use `--listen :8443 --advertise YOUR_PUBLIC_IP:8443`, and allow inbound TCP 8443. See the [root guide](../README.md) for identity storage, revocation, API endpoints, and implementing a protocol.

## Preview, build, and check

From `desktop/frontend`:

```bash
npm run dev
```

Open <http://127.0.0.1:5173>. This browser preview displays the UI and disables connection controls because native desktop networking is required. It never simulates a successful connection. The Wails runtime is loaded from the native asset server when available; the frontend calls the bound Go `backend.Service` methods by their fully qualified names.

```bash
npm run desktop:build
```

Output: `desktop/bin/morphnet` (`morphnet.exe` on Windows). This is an unsigned executable. Linux is the supported/tested platform for this version. Build the frontend before calling `go run .` or `go build` directly, since `frontend/dist` is embedded and not committed. Restart the native app after UI edits.

```bash
npm run build
npx playwright install chromium
npm test
```

The browser suite mocks the Wails binding to test import, cancel, reconnect, errors, connection loss, zero VPN traffic, and layouts at 360 × 500 and 320 × 480. You can supply an existing Chromium through `PLAYWRIGHT_CHROMIUM_EXECUTABLE`. The real HTTPS control flow and shutdown/cancellation behavior are tested separately in Go:

```bash
cd ..
go test -race ./...
go vet ./...
```

The desktop module uses `replace github.com/Kamyab7/MorphNet => ..`; retain the repository's root module alongside it. Fonts and icons are bundled locally: Inter (SIL Open Font License) and Lucide (ISC).

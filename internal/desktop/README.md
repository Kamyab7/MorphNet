# MorphNet Desktop

The desktop implementation lives here, under the root Go module. `cmd/client/main.go` starts `desktop.Run()`, `app.go` creates the Wails window, `service.go` exposes the control client to the frontend, and `assets.go` embeds the generated `frontend/dist` directory. There is no separate desktop Go module or local module replacement.

The compact window is 360 × 500, with a 320 × 480 minimum. Shared protocol interfaces, connection-string parsing, and HTTPS control logic live beside this package under `internal/`.

## Run

The [development container](../../.devcontainer/README.md) installs these dependencies and provides a native desktop on forwarded port 6080. Inside it, use `task run:client` and open that port to see the window.

Requires Go 1.26.8+, Node.js 22.12+, npm, and native platform dependencies. Linux and Windows 11 x64 have routing adapters. See the [Windows client guide](../../docs/windows-client.md) for Windows installation, packaging and the required native validation gate.

On Ubuntu 24.04+ / Debian 13+, install these once:

```bash
sudo apt update
sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev
```

Start the server in a separate terminal, from the repository root:

```bash
go run ./cmd/server
```

It prints a `morphnet://v1/…` connection string. Then launch the desktop app, also from the repository root:

```bash
npm --prefix internal/desktop/frontend ci
npm --prefix internal/desktop/frontend run desktop:dev
```

Alternatively, after installing Go Task, use `task run:client`; it installs frontend dependencies, builds the UI, and runs the client. Once the frontend is built, `go run ./cmd/client` runs the client directly.

Paste the connection string and click the power button. To keep it for later, click the save icon and enter a config name. The config saves immediately, then its flag updates after automatic location detection from the server IP. Saved configs appear in a dropdown; use + to add another or the trash icon to remove the selected config while disconnected. Switching configs while connected reconnects to the selected server. The selected config is remembered across restarts without connecting automatically.

Automatic location detection resolves the server address (preferring IPv4, like the connection client) and looks up its public IP using the HTTPS [country.is API](https://country.is/). Only the server IP is sent; connection credentials are never sent. Private/local IPs skip the lookup. Detection is approximate and has a four-second total deadline. If DNS, internet access, or geolocation is unavailable, the config still saves with a globe icon. Existing saved configs keep their current flags; reimport the same connection string to detect its location again.

Saved connection strings are masked in the UI and stored, unencrypted, in `morphnet/configs.json` under the OS user config directory (`$XDG_CONFIG_HOME` or `~/.config` on Linux). On Windows the location is `%APPDATA%\morphnet\configs.json` with a DACL restricted to the user and SYSTEM. On Linux the directory is owner-only (0700) and the file owner-readable/writable (0600). Writes use platform-specific file replacement. Unsaved connection strings remain in memory only.

The status separately reports server connectivity and MorphWeft raw UDP readiness. A connected server or ready raw transport is **not an active device VPN**: TUN, routing, DNS, and privilege handling require the platform helper installation and a remote server started with OS routing enabled. Download/upload show real payload rates when device routing is active. Click again to disconnect; closing the app cleans up the data transport and control session.

For remote Linux servers, use `go run ./cmd/server --listen :8443 --advertise YOUR_PUBLIC_IP:8443`, and allow inbound TCP and UDP 8443. See the [root guide](../../README.md) for identity storage, API endpoints, and implementing a protocol in your fork.

## Preview and build

From the repository root:

```bash
npm --prefix internal/desktop/frontend run dev
```

Open <http://127.0.0.1:5173>. Browser preview disables connection controls because native desktop networking is required. The native app loads the Wails runtime and calls the bound `internal/desktop.Service` Go methods.

```bash
npm --prefix internal/desktop/frontend run desktop:build
```

Output: `bin/morphnet` (`morphnet.exe` on Windows) at the repository root. This is an unsigned executable. Wails project metadata remains in `internal/desktop/wails.yaml`; the npm scripts and Taskfile select `cmd/client` as the executable entry point.

Build the frontend before testing or building Go packages that import `internal/desktop`, since `frontend/dist` is embedded and not committed. Restart the native app after UI edits.

## Checks

From the repository root, `task test:server` tests the server without desktop dependencies, `task test:race` checks all Go packages, and `task test:frontend` runs browser tests. `task check` runs vet, race checks, and browser tests together. Install Playwright's Chromium once using the browser setup command below. Use `task frontend:dev` for the browser preview.

From the repository root:

```bash
npm --prefix internal/desktop/frontend ci
npm --prefix internal/desktop/frontend run build
go test -race ./...
go vet ./...
```

All Go packages now use these root commands. GTK/WebKit dependencies are required for checks spanning the desktop package. Building only `cmd/server` requires no desktop dependencies.

For browser tests:

```bash
cd internal/desktop/frontend
npx playwright install chromium
npm test
```

The browser suite mocks the Wails binding to test import, cancel, reconnect, errors, connection loss, zero VPN traffic, and both compact window sizes. Supply an existing Chromium through `PLAYWRIGHT_CHROMIUM_EXECUTABLE` if needed. Go tests cover real pinned HTTPS grants, UDP activation and packet exchange, renewal, revocation, and shutdown/cancellation behavior. See the [MorphWeft specification](../protocol/morphweft/SPEC.md) for wire details and the raw packet adapter boundary.

The shared shield logo is `assets/vpn-shield-transparent.png` in this directory. The frontend and native app embed the same file; it also supplies the favicon and README artwork. Linux GTK4 uses `deploy/morphnet.desktop` and the packaged `morphnet.png` for its app-menu and taskbar icon (see the [release installation guide](../../docs/release-desktop.md)).

Fonts and interface icons are bundled locally: Inter (SIL Open Font License) and Lucide (ISC).

## Linux internet routing

Install the root-owned helper service and enable routing on a remote Linux server using the [Linux routing guide](../../docs/linux-routing.md). Keep this desktop process unprivileged. The existing compact UI shows control connectivity, transport readiness and local routing separately. Only active routing enables the power indicator; IPv6 internet is blocked while connected. Browser preview cannot change networking.

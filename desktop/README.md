# MorphNet Desktop

A compact Wails v3 VPN client UI prototype. The 360 × 460 window contains an on/off button, a location picker, and upload/download readings. Minimum window size is 320 × 420. The root Go module, root Taskfile, and existing `cmd/` server code are untouched.

## Run the desktop app

Requires Go 1.26.8+, Node.js 22.12+, npm, and native platform dependencies.

On Ubuntu 24.04+ / Debian 13+, install these once:

```bash
sudo apt update
sudo apt install build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev
```

Then, from the repository root:

```bash
cd desktop/frontend
npm ci
npm run desktop:dev
```

This builds the frontend and opens the native Wails window. Restart the command after UI changes. For browser hot reload instead, use `npm run dev` and open <http://127.0.0.1:5173>.

Windows requires WebView2; macOS requires Xcode Command Line Tools. See the [Wails installation guide](https://wails.io/quick-start/installation/).

## Build and check

From `desktop/frontend`:

```bash
npm run desktop:build
```

Output: `desktop/bin/morphnet` (`morphnet.exe` on Windows). This is an unsigned executable. The frontend is embedded in the binary; build it before running Go commands directly. Wails metadata lives in `desktop/wails.yaml`.

```bash
npm run build
npx playwright install chromium
npm test
```

Browser checks cover the on/off toggle, traffic readings, location changes, keyboard access, and both compact window sizes. An existing Chromium executable can be supplied through `PLAYWRIGHT_CHROMIUM_EXECUTABLE`.

## Demo behavior

The button toggles immediately between Off and On. On shows fixed sample speeds; Off shows zero. Selecting another location switches the demo Off. The location and connection state reset on reload. There is no settings screen, map, sidebar, account, or persisted preference state.

This is UI only: no VPN tunnel, traffic protection, real measurements, server requests, or operating system changes. The existing server is independent and ready for later implementation. The desktop Go code only sets up the window and embedded frontend; frontend state is in `src/App.tsx`, with demo locations in `src/data.ts`.

Fonts and icons are bundled locally: Inter (SIL Open Font License) and Lucide (ISC).

# MorphNet development container

This configuration supports the single root Go module, the headless server, native Wails desktop development, browser preview, and Playwright tests.

## Open and initialize

1. Install a container runtime and VS Code's Dev Containers extension.
2. Open the repository in VS Code and select **Dev Containers: Rebuild and Reopen in Container**. Rebuild is required after changing the image, features, or Dockerfile.
3. Wait for the post-create setup to finish. The first build downloads Go, Node, the desktop environment, Go tools, and Chromium.

The Ubuntu 24.04 image installs GTK4/WebKitGTK 6.0 build dependencies. Official devcontainer features supply Go 1.26.8, Node.js 22, and a Fluxbox desktop with noVNC. The non-root `vscode` account runs development commands. Go Task and the Wails CLI are pinned to this project's versions. The Go extension can install its editor tools when prompted; the image does not install every optional Go tool.

Post-create setup downloads the root Go module dependencies, installs frontend packages from the lockfile, installs Chromium and its Linux dependencies, and builds the embedded frontend assets. It does not start the MorphNet server or desktop client automatically.

## Run the server and native desktop

Inside the container, open two terminals at the repository root:

```bash
# Terminal 1: copy the connection string printed here.
task run:server
```

```bash
# Terminal 2: opens the native application on the container's desktop.
task run:client
```

In VS Code's **Ports** view, open the forwarded **6080** port. If you have not changed forwarding, the address is <http://localhost:6080>. Select **Connect** and enter the desktop password **vscode**. The native MorphNet window appears on that desktop; paste the server's connection string there.

The password is the development default configured in `devcontainer.json`; changing it requires rebuilding. Keep forwarded desktop ports private. No host display sockets, host X11 permissions, or privileged container mode are needed. GTK uses the feature's X11 display with software rendering, and the container has 1 GB of shared memory for WebKit/Chromium.

Both apps run in the same container, so the default `127.0.0.1:8443` connection string works there. The server dashboard is forwarded at **https://localhost:8444**; its initial login is in the private server state directory. Port **8443** is also forwarded for a client running on the host. If VS Code assigns a different local port because 8443 is occupied, a host client needs an advertised endpoint matching that local port. Forwarding does not turn the server's authenticated control API into a webpage. VS Code forwards TCP ports, so its forwarded 8443 port carries HTTPS control only. MorphWeft also needs UDP reachability: use the native app inside this same container, or configure a separate UDP port publication and matching `--udp-listen` / `--udp-advertise` for a host-side client. No automatic host UDP publication is enabled.

## Browser preview and checks

```bash
task frontend:dev
```

Open forwarded port **5173**. This previews the frontend only; it correctly disables native networking. Use port **6080** for the actual desktop app.

```bash
task build
task check
```

The setup includes Chromium, so `task check` can run browser tests as well as Go vet and race checks. Native binaries are written under the ignored root `bin/` directory. The Wails diagnostic command is `wails3 doctor`.

To repeat setup after dependency changes:

```bash
bash .devcontainer/post-create.sh
```

After an npm dependency update, this also installs the browser matching the locked Playwright version. After a container restart, the desktop feature starts the virtual desktop automatically; rerun the MorphNet tasks as needed. Any running native windows are lost when the container stops.

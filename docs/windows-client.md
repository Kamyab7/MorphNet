# Windows 11 x64 client

MorphNet includes a Windows client implementation for Intel/AMD Windows 11.
It connects to the same Linux routing server as the Linux client. Windows servers,
ARM64 clients, split tunneling and automatic reconnection are outside this release.
Native Windows 11 VPN acceptance testing is required before calling a release
fully validated; a build or a hosted Windows Server CI pass is insufficient.

## Install and connect

Download `morphnet-desktop_<version>_windows_amd64_setup.exe` and `SHA256SUMS`
from the same [GitHub release](https://github.com/Kamyab7/MorphNet/releases).
Use `Get-FileHash .\morphnet-desktop_<version>_windows_amd64_setup.exe -Algorithm SHA256`
to compare the installer with the entry in `SHA256SUMS`.

Launch the installer normally from the desktop account that will use MorphNet.
Approve the administrator prompt. If you enter a different administrator's
credentials, the original desktop account remains the authorized user. One
account is authorized per installation. Launching the installer directly from an
elevated terminal instead authorizes that terminal's account on a fresh install.
Upgrades retain the existing authorized account.

The installer puts MorphNet in Program Files, installs the LocalSystem
**MorphNet Helper** service, and adds a Start menu shortcut. If a machine-wide
WebView2 runtime is missing, it downloads and verifies Microsoft's signed
Evergreen bootstrapper; internet access is required for that step. The official
Wintun 0.14.1 DLL and its license are bundled. The application and installer are
unsigned; the bundled Wintun driver is signed by its publisher.

Launch **MorphNet** as your normal user. Paste the Linux server's private
connection string and connect. The server must have OS routing enabled and
accept TCP and UDP 8443 (or its configured ports). Only **Device routing active ·
IPv6 blocked** indicates a working device VPN. Raw transport readiness alone does
not indicate a working VPN. The desktop refuses administrator elevation.

## Routing and failure behavior

The helper creates a dedicated Wintun adapter, assigns the tunnel IPv4 address,
sets MTU 1280 and DNS resolvers 1.1.1.1 / 9.9.9.9, pins the control/UDP server
addresses to their original uplinks, and routes IPv4 internet traffic through the
VPN. Existing default routes and physical-interface DNS settings are not edited.

Dynamic Windows Filtering Platform rules block off-tunnel traffic while connected,
including IPv6 internet and DNS outside the tunnel. Loopback, pinned server
addresses, DHCP and IPv6 neighbor discovery have exceptions. Other local network
traffic is blocked while connected. The helper accepts only bounded, validated
requests from the authorized account over a local-only named pipe; the desktop
verifies that the pipe belongs to the registered LocalSystem service.

Disconnect, desktop exit, pipe loss, transport loss, uplink changes and suspend
end the tunnel. Normal internet access returns after cleanup; reconnect manually.
This is not a persistent kill switch. A helper crash releases its dynamic WFP
session and Wintun handle; the Windows service restarts and recovers journaled
endpoint routes before accepting another connection. Recovery metadata is in
`%ProgramData%\MorphNet`, accessible only to SYSTEM and administrators. Failed
recovery retains its journal and refuses new sessions.

Saved profiles stay in `%APPDATA%\morphnet\configs.json`, unencrypted and protected
by a DACL granting access to the profile owner and SYSTEM. Upgrades and uninstall
preserve these files. Back them up as private credentials.

## Upgrade, uninstall and recovery

Disconnect and close MorphNet before rerunning an installer or uninstalling from
Windows Settings. Upgrades stop the old helper and run its cleanup before replacing
files. Deployment/startup failure restores the previous binaries and service state.
If rollback itself fails, the error reports the backup directory; preserve it and
the recovery journal. Installed WebView2 is shared and remains installed.

Uninstall stops the service, cleans owned networking, then removes the service and
app files. Cleanup failure aborts removal, leaving recovery tools available. It
does not uninstall a Wintun driver that other applications might share.

For recovery, close the app and run these in an administrator PowerShell:

```powershell
Stop-Service MorphNetHelper
& "$env:ProgramFiles\MorphNet\morphnet-helper.exe" --cleanup
Start-Service MorphNetHelper
```

Do not delete `routing.json` to bypass a recovery failure. A route changed by
another administrator is deliberately not removed automatically. Reinstalling
preserves the authorized SID; to change users, uninstall and reinstall from the
new user's normal desktop session.

## Development and packaging

Use Go from `go.mod`, Node 22.12+, npm, and Windows x64. From the repository root:

```powershell
npm --prefix internal/desktop/frontend ci
npm --prefix internal/desktop/frontend run build
go build -o bin/morphnet-helper.exe ./cmd/helper
go run ./cmd/client
```

The VPN requires an installed helper and Wintun DLL; an uninstalled development
build alone does not configure Windows networking. Keep desktop/helper builds
from the same source revision. To build the installer, install NSIS 3.11, then:

```powershell
./scripts/build-release-windows.ps1 -Version v0.1.3
```

The script pins and verifies the Wintun archive, verifies its Authenticode signature,
generates version/icon/manifest resources using pinned `goversioninfo`, and creates
`bin/release/morphnet-desktop_<version>_windows_amd64_setup.exe`.
`-SkipInstaller` leaves a test payload in `bin/windows-build/payload`.

## Native acceptance gate

Use a disposable Windows 11 x64 VM and a separate Linux routing server. Record
Windows build, MorphNet commit/version, adapter/route/DNS snapshots and results.
Never run destructive lifecycle testing on the developer's primary network.

1. Install as a standard user with alternate administrator credentials. Confirm
   that only the original account can use the helper, the desktop is unelevated,
   the helper is LocalSystem, and another pipe server cannot reserve its name.
2. Save, edit, select and remove profiles; restart the desktop. Confirm persistence
   in the original user's AppData and that another ordinary user cannot read it.
3. Connect to the Linux server. Verify browser HTTPS traffic and sustained uploads /
   downloads use the server's public IPv4; confirm counters reflect real payloads.
4. Capture on the uplink: verify no off-tunnel IPv4 payload, IPv6 internet or DNS
   traffic escapes, including connections established before VPN activation.
   Verify DNS resolves, pinned TCP/UDP endpoints work and DHCP/ND still function.
5. Disconnect and compare network state with the baseline. Unrelated routes and
   physical-interface DNS must be unchanged. Repeat connect/disconnect and switch
   profiles while connected.
6. Terminate the desktop, terminate the helper, stop/restart the service, lose the
   server, change uplinks and suspend/resume. Verify cleanup, restored internet,
   truthful UI status, preserved unrelated state and successful manual reconnect.
7. Upgrade successfully, inject a helper startup/deployment failure and confirm
   rollback, then uninstall. Check missing WebView2 and rejected UAC behavior.
   Confirm corrupt recovery journals refuse activation and preserve evidence.

CI covers Windows compilation, client unit/race tests, pipe security, setup fault
injection, storage ACLs, installer transaction fixtures and installer packaging.
The native acceptance gate above remains separate and must be completed before
claiming validated Windows VPN support.

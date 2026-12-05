# Install the Linux desktop release

Run the installer from your normal desktop account using sudo (Ubuntu 24.04+
or Debian 13+, Linux amd64/arm64):

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-client.sh | sudo bash
```

This installs runtime dependencies, verifies the downloaded desktop archive
against the release's `SHA256SUMS`, installs `morphnet`, adds it to the app menu,
and enables a root-owned helper service authorized only for your user ID.
When the release includes the shield icon, the installer also installs it for
the app-menu and taskbar launcher. Older archives use the system VPN icon.
It uses prebuilt binaries; Go, Node, and build tools are not needed.
Launch **MorphNet** from your app menu or run `morphnet` as your normal user.

The host must already have `/dev/net/tun`, running systemd, and active
systemd-resolved in stub mode, with `/etc/resolv.conf` linking to
`/run/systemd/resolve/stub-resolv.conf`. The installer reports missing
requirements without replacing your DNS configuration.

To pin both the installer and binaries to a release:

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/download/v0.1.1/install-client.sh | sudo bash -s -- --version v0.1.1
```

Run with `--help` for all options. `--repo OWNER/REPO` selects a fork's releases.
When invoking from a root shell, pass `--user YOUR_DESKTOP_USERNAME` explicitly;
the client itself must run without sudo. One desktop user is authorized per host.
Use `--dry-run --user YOUR_DESKTOP_USERNAME` to preview without making changes.

Before rerunning the installer to upgrade, disconnect and close MorphNet.
The installer stops the old helper while its cleanup executable is still
installed, replaces both binaries, and verifies the new helper's socket owner
and permissions. Failed deployment/startup restores previous files and service
state; installed dependency packages remain. If rollback cannot finish, backups
are retained in the reported temporary directory. Recovery journals are never
deleted. Existing manually installed services/files are refused: upgrade those
using the manual instructions below, or stop and remove the old manual
installation before using the installer.

Standalone installers are published starting with v0.1.1. Older releases such
as v0.1.0 include desktop archives and can be installed manually:

Use the archive matching your machine: `amd64` for x86_64, `arm64` for aarch64.
Download it and `SHA256SUMS` from the same GitHub release. From the download
directory, substitute the actual tag and architecture:

```bash
sha256sum --ignore-missing --check SHA256SUMS
tar -xzf morphnet-desktop_v0.1.0_linux_amd64.tar.gz
```

Confirm the checksum check reports `OK` for your desktop archive before
extracting it. On Ubuntu 24.04+ / Debian 13+, install runtime dependencies:

```bash
sudo apt update
sudo apt install libgtk-4-1 libwebkitgtk-6.0-4 iproute2 nftables systemd-resolved
```

Full-device routing requires `/dev/net/tun`, systemd, and systemd-resolved in
stub mode (`/etc/resolv.conf` pointing to
`/run/systemd/resolve/stub-resolv.conf`). Configure the helper for the numeric UID
of the desktop user. Run these commands as that user from the extracted directory:

```bash
id -u
sed "s/--uid 1000/--uid $(id -u)/g" morphnet-helper.service > morphnet-helper-local.service
sudo install -D -o root -g root -m 0755 morphnet-helper /usr/local/libexec/morphnet-helper
sudo install -o root -g root -m 0644 morphnet-helper-local.service /etc/systemd/system/morphnet-helper.service
sudo systemctl daemon-reload
sudo systemctl enable --now morphnet-helper.service
sudo install -m 0755 morphnet /usr/local/bin/morphnet
# Current archives include the shield icon and desktop launcher.
if [ -f morphnet.png ] && [ -f morphnet.desktop ]; then
  sudo install -D -m 0644 morphnet.png /usr/local/share/pixmaps/morphnet.png
  sudo install -D -m 0644 morphnet.desktop /usr/local/share/applications/morphnet.desktop
fi
morphnet
```

When included in the archive, the launcher uses the bundled shield icon and
appears as **MorphNet** in your app menu.

The desktop runs as your normal user. Paste the private connection string from
your remote routing server. Only the **Device routing active · IPv6 blocked**
status means device routing is ready.

To upgrade, disconnect and close the app, stop the helper with
`sudo systemctl stop morphnet-helper`, then repeat installation with a verified
new archive. Start the helper again with `sudo systemctl start morphnet-helper`.
Keep the helper and desktop from the same release.

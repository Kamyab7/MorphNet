# Install the Linux desktop release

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
sudo install -D -m 0644 morphnet.png /usr/local/share/pixmaps/morphnet.png
sudo install -D -m 0644 morphnet.desktop /usr/local/share/applications/morphnet.desktop
morphnet
```

The launcher uses the bundled shield icon and appears as **MorphNet** in your app menu.

The desktop runs as your normal user. Paste the private connection string from
your remote routing server. Only the **Device routing active · IPv6 blocked**
status means device routing is ready.

To upgrade, disconnect and close the app, stop the helper with
`sudo systemctl stop morphnet-helper`, then repeat installation with a verified
new archive. Start the helper again with `sudo systemctl start morphnet-helper`.
Keep the helper and desktop from the same release.

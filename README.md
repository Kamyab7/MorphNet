<p align="center">
  <img src="internal/desktop/assets/vpn-shield-transparent.png" alt="MorphNet shield" width="144" />
</p>

# MorphNet

An experimental Linux VPN with a desktop client and a self-hosted server.

## Quick setup

Supports Linux amd64 and arm64. The installers download the latest stable release.

### Server

Run on an Ubuntu/Debian server with systemd. Allow inbound **TCP and UDP 8443**.

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-server.sh | sudo bash
```

The installer starts the server and prints your private connection string and dashboard login.
Open **https://YOUR_SERVER:8444** to manage devices, traffic and settings; allow inbound **TCP 8444**.

### Client

Run on your desktop: Ubuntu 24.04+ or Debian 13+, with systemd-resolved running in stub mode.

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-client.sh | sudo bash
```

Open **MorphNet** from your app menu, or run `morphnet` without sudo. Paste the server's connection string to connect.

## Documentation

- [Server dashboard and administrator login](docs/server-dashboard.md)
- [Server setup and Linux routing](docs/linux-routing.md)
- [Client installation and upgrades](docs/release-desktop.md)
- [Development setup](.devcontainer/README.md)
- [Desktop development](internal/desktop/README.md)
- [MorphWeft protocol](internal/protocol/morphweft/SPEC.md)

## Builds and releases

Pull requests to `master` run build and test checks. Version tags such as `v0.1.1` publish tested server and client builds to [GitHub Releases](https://github.com/Kamyab7/MorphNet/releases).

## License

[MIT](LICENSE) © 2026 Kamyab Valipour.

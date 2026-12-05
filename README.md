<p align="center">
  <img src="internal/desktop/assets/vpn-shield-transparent.png" alt="MorphNet shield" width="144" />
</p>

# MorphNet

An experimental VPN with Linux and Windows desktop clients and a self-hosted Linux server.

## Quick setup

Linux supports amd64 and arm64. A Windows 11 x64 client installer is also available in releases that include Windows assets. Linux installers download the latest stable release.

### Server

Run on an Ubuntu/Debian server with systemd. Allow inbound **TCP and UDP 8443**.

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-server.sh | sudo bash
```

The installer starts the server and prints your private connection string and dashboard login.
Open **https://YOUR_SERVER:8444** to manage devices, traffic and settings; allow inbound **TCP 8444**.

### Linux client

Run on your desktop: Ubuntu 24.04+ or Debian 13+, with systemd-resolved running in stub mode.

```bash
curl -fsSL https://github.com/Kamyab7/MorphNet/releases/latest/download/install-client.sh | sudo bash
```

Open **MorphNet** from your app menu, or run `morphnet` without sudo. Paste the server's connection string to connect.

### Windows client

Download the Windows x64 setup executable from [GitHub Releases](https://github.com/Kamyab7/MorphNet/releases), launch it from your normal account, and approve installation of the helper service. See the [Windows client guide](docs/windows-client.md) for setup and native validation status.

## Documentation

- [Server dashboard and administrator login](docs/server-dashboard.md)
- [Server setup and Linux routing](docs/linux-routing.md)
- [Windows client installation, development and validation](docs/windows-client.md)
- [Linux client installation and upgrades](docs/release-desktop.md)
- [Development setup](.devcontainer/README.md)
- [Desktop development](internal/desktop/README.md)
- [MorphWeft protocol](internal/protocol/morphweft/SPEC.md)

## Builds and releases

Pull requests to `master` run build and test checks. Version tags such as `v0.1.1` publish tested server and client builds to [GitHub Releases](https://github.com/Kamyab7/MorphNet/releases).

## License

[MIT](LICENSE) © 2026 Kamyab Valipour.

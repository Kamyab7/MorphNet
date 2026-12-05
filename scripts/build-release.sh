#!/usr/bin/env bash
# Build native Linux archives. Build both embedded frontends before calling this.
set -euo pipefail
cd "$(dirname "$0")/.."
version=${1:?Usage: scripts/build-release.sh vMAJOR.MINOR.PATCH[-PRERELEASE]}
[[ "$version" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ ]] || {
  printf 'Expected a version tag such as v1.2.3 or v1.2.3-rc.1\n' >&2; exit 1;
}
[[ $(go env GOOS) == linux ]] || { printf 'Linux build host required\n' >&2; exit 1; }
arch=$(go env GOARCH)
[[ "$arch" == amd64 || "$arch" == arm64 ]] || { printf 'Unsupported architecture\n' >&2; exit 1; }
output="$PWD/bin/release"
mkdir -p "$output"
scratch=$(mktemp -d)
trap 'rm -rf -- "$scratch"' EXIT
mkdir "$scratch/server" "$scratch/desktop"
CGO_ENABLED=1 go build -trimpath -tags "netgo osusergo sqlite_omit_load_extension" -ldflags "-linkmode external -extldflags -static -X main.buildVersion=$version" -o "$scratch/server/morphnet-server" ./cmd/server
CGO_ENABLED=0 go build -trimpath -o "$scratch/desktop/morphnet-helper" ./cmd/helper
CGO_ENABLED=1 go build -trimpath -o "$scratch/desktop/morphnet" ./cmd/client
cp deploy/morphnet-server.service LICENSE "$scratch/server/"
cp deploy/morphnet-helper.service LICENSE "$scratch/desktop/"
cp internal/desktop/assets/vpn-shield-transparent.png "$scratch/desktop/morphnet.png"
cp deploy/morphnet.desktop "$scratch/desktop/"
cp docs/release-desktop.md "$scratch/desktop/README.md"
tar -czf "$output/morphnet-server_${version}_linux_${arch}.tar.gz" -C "$scratch/server" morphnet-server morphnet-server.service LICENSE
tar -czf "$output/morphnet-desktop_${version}_linux_${arch}.tar.gz" -C "$scratch/desktop" morphnet morphnet-helper morphnet-helper.service morphnet.png morphnet.desktop LICENSE README.md
printf 'Built Linux %s release archives in %s\n' "$arch" "$output"

#!/usr/bin/env bash
set -euo pipefail

repository_dir="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repository_dir"

go install github.com/go-task/task/v3/cmd/task@v3.42.1
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0
go mod download

task frontend:install
(
  cd internal/desktop/frontend
  npx --no-install playwright install --with-deps chromium
)
task frontend:build
task dashboard:build

printf '\nMorphNet is ready.\n'
printf 'Server: task run:server\nDesktop: task run:client\nChecks: task check\n'
printf 'Open forwarded port 6080 to see native windows (desktop password: vscode).\n'

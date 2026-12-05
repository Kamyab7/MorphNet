package desktop

import "embed"

//go:embed all:frontend/dist
var assets embed.FS

//go:embed assets/vpn-shield-transparent.png
var appIcon []byte

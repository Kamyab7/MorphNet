//go:build linux

package main

import (
	"context"

	"github.com/Kamyab7/MorphNet/internal/netroute"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

func routeServer(ctx context.Context, p protocol.Session, egress string) (protocol.Session, error) {
	return netroute.StartServer(ctx, p.(morphweft.PacketServer), egress)
}
func cleanupRouting() error { return netroute.CleanupServer() }

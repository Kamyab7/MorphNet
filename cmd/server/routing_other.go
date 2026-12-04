//go:build !linux

package main

import (
	"context"
	"errors"

	"github.com/Kamyab7/MorphNet/internal/protocol"
)

func routeServer(context.Context, protocol.Session, string) (protocol.Session, error) {
	return nil, errors.New("server routing requires Linux")
}
func cleanupRouting() error { return errors.New("server routing requires Linux") }

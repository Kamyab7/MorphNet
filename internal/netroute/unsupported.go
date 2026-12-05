//go:build !linux && !windows

package netroute

import (
	"context"
	"errors"

	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

type Device struct{}

func (*Device) Done() <-chan struct{} { return nil }
func (*Device) Err() error            { return nil }
func (*Device) Close() error          { return nil }
func Activate(context.Context, Request, morphweft.PacketSession) (*Device, error) {
	return nil, errors.New("device routing is currently supported on Linux only")
}

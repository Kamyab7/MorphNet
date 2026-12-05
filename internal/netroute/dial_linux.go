package netroute

import (
	"context"
	"net"
	"time"
)

func dialHelper(ctx context.Context) (net.Conn, error) {
	c, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", SocketPath)
	if err != nil {
		return nil, err
	}
	if !rootPeer(c) {
		c.Close()
		return nil, ErrHelper
	}
	return c, nil
}

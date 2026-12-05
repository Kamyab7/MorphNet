//go:build linux || windows

package netroute

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

// Device is the unprivileged bridge to a single authenticated helper connection.
// A closed helper connection or transport immediately tears down the bridge.
type Device struct {
	conn   net.Conn
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	err    error
	cancel context.CancelFunc
}

func (d *Device) Done() <-chan struct{} { return d.done }
func (d *Device) Err() error            { d.mu.Lock(); defer d.mu.Unlock(); return d.err }
func (d *Device) stop(err error) {
	d.once.Do(func() {
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
		if d.cancel != nil {
			d.cancel()
		}
		d.conn.Close()
		close(d.done)
	})
}
func (d *Device) Close() error { d.stop(nil); return nil }

func Activate(ctx context.Context, req Request, p morphweft.PacketSession) (*Device, error) {
	if req.Validate() != nil {
		return nil, ErrSetup
	}
	c, e := dialHelper(ctx)
	if e != nil {
		return nil, ErrHelper
	}
	ctx, cancel := context.WithCancel(ctx)
	d := &Device{conn: c, done: make(chan struct{}), cancel: cancel}
	go func() {
		select {
		case <-ctx.Done():
			d.stop(nil)
		case <-d.done:
		}
	}()
	c.SetDeadline(time.Now().Add(25 * time.Second))
	b, _ := json.Marshal(req)
	if writeFrame(c, b) != nil {
		d.Close()
		return nil, ErrHelper
	}
	b, e = readFrame(c, 4096)
	if e != nil || string(b) != "ready" {
		d.Close()
		return nil, ErrSetup
	}
	c.SetDeadline(time.Time{})
	go func() {
		for {
			b, e := readFrame(c, MTU)
			if e != nil {
				d.stop(ErrLost)
				return
			}
			if e = p.WritePacket(ctx, b); e != nil && !errors.Is(e, morphweft.ErrQueueFull) && !errors.Is(e, morphweft.ErrPacket) {
				d.stop(ErrLost)
				return
			}
		}
	}()
	go func() {
		for {
			b, e := p.ReadPacket(ctx)
			if e != nil {
				d.stop(ErrLost)
				return
			}
			if writeFrame(c, b) != nil {
				d.stop(ErrLost)
				return
			}
		}
	}()
	return d, nil
}

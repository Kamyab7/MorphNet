package morphweft

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol"
)

type client struct {
	times *timing
	renew func(context.Context) (json.RawMessage, error)
}

func (c *client) SetConfigRenewer(renew func(context.Context) (json.RawMessage, error)) {
	c.renew = renew
}
func (c *client) Connect(ctx context.Context, data json.RawMessage) (protocol.Session, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	g, err := parseGrant(data, time.Now())
	if err != nil {
		return nil, err
	}
	address, err := net.ResolveUDPAddr("udp", g.Endpoint)
	if err != nil {
		return nil, ErrConfig
	}
	conn, err := net.DialUDP("udp", nil, address)
	if err != nil {
		return nil, errors.New("cannot open MorphWeft UDP connection")
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &connection{conn: conn, ctx: lifetime, cancel: cancel, done: make(chan struct{}), routes: map[[16]byte]*peer{}, incoming: make(chan received, 256), times: c.times, renew: c.renew, renewSignal: make(chan struct{}, 1)}
	go s.readLoop()
	go func() { <-lifetime.Done(); s.fail(nil) }()
	p, err := s.addPeer(g)
	if err == nil {
		err = p.activate(lifetime)
	}
	if err == nil && !p.isReady() {
		err = ErrClosed
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		s.fail(err)
		return nil, err
	}
	s.mu.Lock()
	s.current = p
	s.mu.Unlock()
	go s.maintenance()
	return s, nil
}

type connection struct {
	mu          sync.Mutex
	conn        *net.UDPConn
	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	once        sync.Once
	err         error
	routes      map[[16]byte]*peer
	current     *peer
	incoming    chan received
	traffic     traffic
	times       *timing
	renew       func(context.Context) (json.RawMessage, error)
	renewSignal chan struct{}
	renewing    bool
	nextRenew   time.Time
}

func (s *connection) Stats() protocol.Stats {
	return protocol.Stats{UploadedBytes: s.traffic.up.Load(), DownloadedBytes: s.traffic.down.Load()}
}
func (s *connection) Done() <-chan struct{} { return s.done }
func (s *connection) Err() error            { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *connection) Close() error {
	s.mu.Lock()
	p := s.current
	s.mu.Unlock()
	if p != nil {
		_ = p.send(record{kind: closeRecord})
	}
	s.fail(nil)
	return nil
}
func (s *connection) fail(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.err = err
		s.cancel()
		peers := s.snapshotLocked()
		clear(s.routes)
		s.mu.Unlock()
		s.conn.Close()
		for _, p := range peers {
			p.fail(nil)
		}
		close(s.done)
	})
}
func (s *connection) snapshotLocked() []*peer {
	all := make([]*peer, 0, len(s.routes))
	for _, p := range s.routes {
		all = append(all, p)
	}
	return all
}
func (s *connection) addPeer(g Grant) (*peer, error) {
	address, err := net.ResolveUDPAddr("udp", g.Endpoint)
	if err != nil || canonicalAddress(address.AddrPort()) != canonicalAddress(s.conn.RemoteAddr().(*net.UDPAddr).AddrPort()) {
		return nil, ErrConfig
	}
	p, err := newPeer(s.ctx, g, true, s.times, func(data []byte, _ netip.AddrPort) error { _, err := s.conn.Write(data); return err })
	if err != nil {
		return nil, err
	}
	p.address = canonicalAddress(address.AddrPort())
	p.onSent = func(count int) { s.traffic.up.Add(uint64(count)) }
	p.deliver = func(peer *peer, data []byte) {
		select {
		case s.incoming <- received{peer: peer, data: data}:
		default:
		}
	}
	p.onClose = func(p *peer) {
		s.mu.Lock()
		if s.routes[p.rx.tag] == p {
			delete(s.routes, p.rx.tag)
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, ErrClosed
	}
	if len(s.routes) >= 3 || s.routes[p.rx.tag] != nil {
		return nil, ErrConfig
	}
	s.routes[p.rx.tag] = p
	return p, nil
}
func (s *connection) readLoop() {
	buffer := make([]byte, MaxDatagram+1)
	for {
		n, address, err := s.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if s.ctx.Err() == nil {
				s.fail(errors.New("MorphWeft UDP receive failed"))
			}
			return
		}
		if n < 24 || n > MaxDatagram {
			continue
		}
		tag := [16]byte(buffer[:16])
		s.mu.Lock()
		p := s.routes[tag]
		s.mu.Unlock()
		if p != nil {
			p.handle(buffer[:n], address)
		}
	}
}
func (s *connection) RequestRenewal() {
	select {
	case s.renewSignal <- struct{}{}:
	default:
	}
}
func (s *connection) maintenance() {
	ticker := time.NewTicker(s.times.tick)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.renewSignal:
			s.startRenewal()
		case now := <-ticker.C:
			s.mu.Lock()
			peers := s.snapshotLocked()
			current := s.current
			s.mu.Unlock()
			for _, p := range peers {
				p.maintain(now)
			}
			if current != nil {
				select {
				case <-current.done:
					s.mu.Lock()
					stillCurrent := s.current == current
					s.mu.Unlock()
					if stillCurrent {
						err := current.failure()
						if err == nil {
							err = ErrClosed
						}
						s.fail(err)
						return
					}
				default:
				}
				if now.Sub(current.created) >= s.times.renewAfter || current.tx.sent() >= s.times.softLimit {
					s.startRenewal()
				}
			}
		}
	}
}
func (s *connection) startRenewal() {
	s.mu.Lock()
	if s.renew == nil || s.renewing || s.ctx.Err() != nil || time.Now().Before(s.nextRenew) {
		s.mu.Unlock()
		return
	}
	s.renewing = true
	old := s.current
	s.mu.Unlock()
	go func() {
		defer func() { s.mu.Lock(); s.renewing = false; s.nextRenew = time.Now().Add(time.Second); s.mu.Unlock() }()
		ctx, cancel := context.WithTimeout(s.ctx, 15*time.Second)
		defer cancel()
		data, err := s.renew(ctx)
		if err != nil {
			return
		}
		g, err := parseGrant(data, time.Now())
		if err != nil || old == nil || g.IPv4 != old.grant.IPv4 || g.IPv6 != old.grant.IPv6 || g.C2S.Key == old.grant.C2S.Key || g.S2C.Key == old.grant.S2C.Key {
			return
		}
		p, err := s.addPeer(g)
		if err != nil {
			return
		}
		if err = p.activate(ctx); err != nil {
			p.fail(err)
			return
		}
		s.mu.Lock()
		if s.ctx.Err() != nil {
			s.mu.Unlock()
			p.fail(nil)
			return
		}
		s.current = p
		old.mu.Lock()
		old.retireAt = time.Now().Add(s.times.grace)
		old.mu.Unlock()
		s.mu.Unlock()
	}()
}
func (s *connection) WritePacket(ctx context.Context, packet []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.ctx.Err() != nil {
		return ErrClosed
	}
	source, _, err := packetAddresses(packet)
	if err != nil {
		return err
	}
	s.mu.Lock()
	p := s.current
	s.mu.Unlock()
	if p == nil || !p.isReady() {
		return ErrNotReady
	}
	if !leaseMatches(source, p.grant) {
		return ErrPacket
	}
	return p.queue.push(packet)
}
func (s *connection) ReadPacket(ctx context.Context) ([]byte, error) {
	for {
		if s.ctx.Err() != nil {
			return nil, ErrClosed
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.ctx.Done():
			return nil, ErrClosed
		case r := <-s.incoming:
			if !r.peer.isReady() {
				continue
			}
			s.traffic.down.Add(uint64(len(r.data)))
			return r.data, nil
		}
	}
}

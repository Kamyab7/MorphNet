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

type serverDriver struct{ times *timing }
type owner struct {
	traffic          traffic
	id               string
	ipv4, ipv6       string
	grants           map[string]*peer
	pending, current *peer
}
type received struct {
	peer     *peer
	clientID string
	data     []byte
}
type serverSession struct {
	mu           sync.Mutex
	conn         *net.UDPConn
	endpoint     string
	pool4, pool6 netip.Prefix
	maxClients   int
	owners       map[string]*owner
	routes       map[[16]byte]*peer
	times        *timing
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	once         sync.Once
	err          error
	incoming     chan received
	traffic      traffic
}

func (d *serverDriver) Start(ctx context.Context, data json.RawMessage) (protocol.Session, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	var cfg ServerConfig
	if decodeJSON(data, &cfg) != nil {
		return nil, ErrConfig
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8443"
	}
	if cfg.IPv4Pool == "" {
		cfg.IPv4Pool = "10.89.0.0/24"
	}
	if cfg.IPv6Pool == "" {
		cfg.IPv6Pool = "fd53:4d4e:1::/64"
	}
	if cfg.MaxClients == 0 {
		cfg.MaxClients = 128
	}
	pool4, a := netip.ParsePrefix(cfg.IPv4Pool)
	pool6, b := netip.ParsePrefix(cfg.IPv6Pool)
	if a != nil || b != nil || !pool4.Addr().Is4() || pool4.Bits() < 8 || pool4.Bits() > 30 || !pool6.Addr().Is6() || pool6.Addr().Is4In6() || pool6.Bits() > 120 || cfg.MaxClients < 1 || cfg.MaxClients > 1024 || pool4 != pool4.Masked() || pool6 != pool6.Masked() || pool4.Addr().IsUnspecified() || pool4.Addr().IsMulticast() || pool6.Addr().IsUnspecified() || pool6.Addr().IsMulticast() {
		return nil, ErrConfig
	}
	if cfg.MaxClients > int((uint64(1)<<uint(32-pool4.Bits()))-3) {
		return nil, ErrConfig
	}
	address, err := net.ResolveUDPAddr("udp", cfg.Listen)
	if err != nil {
		return nil, ErrConfig
	}
	conn, err := net.ListenUDP("udp", address)
	if err != nil {
		return nil, errors.New("cannot open MorphWeft UDP listener")
	}
	endpoint := cfg.Advertise
	if endpoint == "" {
		endpoint = conn.LocalAddr().String()
	}
	if !endpointValid(endpoint) {
		conn.Close()
		return nil, ErrConfig
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &serverSession{conn: conn, endpoint: endpoint, pool4: pool4, pool6: pool6, maxClients: cfg.MaxClients, owners: map[string]*owner{}, routes: map[[16]byte]*peer{}, times: d.times, ctx: lifetime, cancel: cancel, done: make(chan struct{}), incoming: make(chan received, 256)}
	go s.readLoop()
	go s.maintenance()
	go func() { <-lifetime.Done(); s.fail(nil) }()
	return s, nil
}
func (s *serverSession) Stats() protocol.Stats {
	return protocol.Stats{UploadedBytes: s.traffic.up.Load(), DownloadedBytes: s.traffic.down.Load()}
}
func (s *serverSession) Done() <-chan struct{} { return s.done }
func (s *serverSession) Err() error            { s.mu.Lock(); defer s.mu.Unlock(); return s.err }
func (s *serverSession) Close() error          { s.fail(nil); return nil }
func (s *serverSession) fail(err error) {
	s.once.Do(func() {
		s.mu.Lock()
		s.err = err
		s.cancel()
		peers := s.snapshotLocked()
		clear(s.routes)
		clear(s.owners)
		s.mu.Unlock()
		s.conn.Close()
		for _, p := range peers {
			p.fail(nil)
		}
		close(s.done)
	})
}
func (s *serverSession) snapshotLocked() []*peer {
	all := make([]*peer, 0, len(s.routes))
	for _, p := range s.routes {
		all = append(all, p)
	}
	return all
}
func (s *serverSession) maintenance() {
	ticker := time.NewTicker(s.times.tick)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			peers := s.snapshotLocked()
			s.mu.Unlock()
			for _, p := range peers {
				p.maintain(now)
			}
		}
	}
}
func (s *serverSession) readLoop() {
	buffer := make([]byte, MaxDatagram+1)
	for {
		n, address, err := s.conn.ReadFromUDPAddrPort(buffer)
		if err != nil {
			if s.ctx.Err() == nil {
				s.fail(errors.New("MorphWeft UDP listener failed"))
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
func (s *serverSession) allocateLocked(id string) (*owner, error) {
	if len(s.owners) >= s.maxClients {
		return nil, errors.New("MorphWeft client limit reached")
	}
	used := map[string]bool{}
	for _, o := range s.owners {
		used[o.ipv4] = true
	}
	a, b := s.pool4.Addr().Next().Next(), s.pool6.Addr().Next().Next()
	for range s.maxClients + 1 {
		if !s.pool4.Contains(a) || !s.pool6.Contains(b) {
			break
		}
		if !used[a.String()] {
			o := &owner{id: id, ipv4: a.String(), ipv6: b.String(), grants: map[string]*peer{}}
			s.owners[id] = o
			return o, nil
		}
		a = a.Next()
		b = b.Next()
	}
	return nil, errors.New("MorphWeft address pool exhausted")
}
func (s *serverSession) NewClientConfig(ctx context.Context, id string) (json.RawMessage, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if id == "" || len(id) > 128 {
		return nil, ErrConfig
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	o := s.owners[id]
	var err error
	if o == nil {
		o, err = s.allocateLocked(id)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	now := time.Now()
	g := Grant{Protocol: ID, ID: secret(16), Endpoint: s.endpoint, IPv4: o.ipv4, IPv6: o.ipv6, MTU: MTU, ActivateBy: now.Add(s.times.activation), ExpiresAt: now.Add(s.times.keyLife), C2S: Direction{Key: secret(32), NoncePrefix: secret(4), RoutingTag: secret(16)}, S2C: Direction{Key: secret(32), NoncePrefix: secret(4), RoutingTag: secret(16)}}
	// Routing tags are looked up before authentication. Regenerate on the
	// exceedingly unlikely collision instead of replacing another peer.
	tagBytes, _ := decodeSecret(g.C2S.RoutingTag, 16)
	tag := [16]byte(tagBytes)
	for s.routes[tag] != nil {
		g.C2S.RoutingTag = secret(16)
		tagBytes, _ = decodeSecret(g.C2S.RoutingTag, 16)
		tag = [16]byte(tagBytes)
	}
	p, err := newPeer(s.ctx, g, false, s.times, func(data []byte, address netip.AddrPort) error {
		_, err := s.conn.WriteToUDPAddrPort(data, address)
		return err
	})
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	p.onSent = func(count int) { s.traffic.up.Add(uint64(count)); o.traffic.down.Add(uint64(count)) }
	p.deliver = func(peer *peer, data []byte) {
		select {
		case s.incoming <- received{peer: peer, clientID: id, data: data}:
		default:
		}
	}
	p.onReady = func(p *peer) { s.activateOwner(o, p) }
	p.onClose = func(p *peer) {
		s.mu.Lock()
		if s.routes[tag] == p {
			delete(s.routes, tag)
		}
		delete(o.grants, p.grant.ID)
		if o.pending == p {
			o.pending = nil
		}
		if o.current == p {
			o.current = nil
		}
		s.mu.Unlock()
	}
	previous := o.pending
	o.pending = p
	o.grants[g.ID] = p
	s.routes[tag] = p
	s.mu.Unlock()
	if previous != nil {
		previous.fail(nil)
	}
	encoded, err := json.Marshal(g)
	if err != nil {
		return nil, ErrConfig
	}
	return encoded, nil
}
func (s *serverSession) activateOwner(o *owner, p *peer) {
	s.mu.Lock()
	if s.ctx.Err() != nil || s.owners[o.id] != o || o.grants[p.grant.ID] != p {
		s.mu.Unlock()
		p.fail(nil)
		return
	}
	var obsolete []*peer
	for _, other := range o.grants {
		if other != p && other != o.current && other != o.pending {
			obsolete = append(obsolete, other)
		}
	}
	if old := o.current; old != nil && old != p {
		old.mu.Lock()
		old.retireAt = time.Now().Add(s.times.grace)
		old.mu.Unlock()
	}
	o.current = p
	if o.pending == p {
		o.pending = nil
	}
	s.mu.Unlock()
	for _, old := range obsolete {
		old.fail(nil)
	}
}
func (s *serverSession) RevokeClient(id string) error {
	s.mu.Lock()
	o := s.owners[id]
	delete(s.owners, id)
	var peers []*peer
	if o != nil {
		for _, p := range o.grants {
			peers = append(peers, p)
		}
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.fail(nil)
	}
	return nil
}
func (s *serverSession) NeedsRenewal(id string) bool {
	s.mu.Lock()
	o := s.owners[id]
	var p *peer
	if o != nil {
		p = o.current
	}
	s.mu.Unlock()
	return p != nil && p.tx.sent() >= s.times.softLimit
}
func (s *serverSession) WritePacket(ctx context.Context, id string, packet []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.ctx.Err() != nil {
		return ErrClosed
	}
	_, destination, err := packetAddresses(packet)
	if err != nil {
		return err
	}
	s.mu.Lock()
	o := s.owners[id]
	var p *peer
	if o != nil {
		p = o.current
	}
	s.mu.Unlock()
	if p == nil || !p.isReady() {
		return ErrNotReady
	}
	if !leaseMatches(destination, p.grant) {
		return ErrPacket
	}
	return p.queue.push(packet)
}
func (s *serverSession) ReadPacket(ctx context.Context) (PeerPacket, error) {
	for {
		if s.ctx.Err() != nil {
			return PeerPacket{}, ErrClosed
		}
		select {
		case <-ctx.Done():
			return PeerPacket{}, ctx.Err()
		case <-s.ctx.Done():
			return PeerPacket{}, ErrClosed
		case r := <-s.incoming:
			if !r.peer.isReady() {
				continue
			}
			s.traffic.down.Add(uint64(len(r.data)))
			s.mu.Lock()
			if o := s.owners[r.clientID]; o != nil {
				o.traffic.up.Add(uint64(len(r.data)))
			}
			s.mu.Unlock()
			return PeerPacket{ClientID: r.clientID, Data: r.data}, nil
		}
	}
}

func (s *serverSession) PeerStats(id string) protocol.PeerStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.owners[id]
	if o == nil {
		return protocol.PeerStats{}
	}
	v := protocol.PeerStats{IPv4: o.ipv4, IPv6: o.ipv6, UploadedBytes: o.traffic.up.Load(), DownloadedBytes: o.traffic.down.Load()}
	if p := o.current; p != nil {
		p.mu.Lock()
		v.Ready = p.activated && !p.closed
		v.LastSeen = p.lastSeen
		p.mu.Unlock()
	}
	return v
}

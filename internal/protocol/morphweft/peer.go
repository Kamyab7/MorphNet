package morphweft

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"net/netip"
	"sync"
	"time"
)

type peer struct {
	mu                                    sync.Mutex
	grant                                 Grant
	client                                bool
	tx, rx                                *codec
	queue                                 *packetQueue
	assembly                              reassembler
	times                                 *timing
	created, lastSeen, lastSent, retireAt time.Time
	address                               netip.AddrPort
	clientNonce, serverNonce              []byte
	activated, closed                     bool
	ready                                 chan struct{}
	done                                  chan struct{}
	err                                   error
	ctx                                   context.Context
	cancel                                context.CancelFunc
	readyOnce, closeOnce                  sync.Once
	write                                 func([]byte, netip.AddrPort) error
	deliver                               func(*peer, []byte)
	onSent                                func(int)
	onReady                               func(*peer)
	onClose                               func(*peer)
}

func newPeer(ctx context.Context, g Grant, client bool, t *timing, write func([]byte, netip.AddrPort) error) (*peer, error) {
	tx, rx := g.S2C, g.C2S
	if client {
		tx, rx = g.C2S, g.S2C
	}
	sender, err := newCodec(tx)
	if err != nil {
		return nil, err
	}
	receiver, err := newCodec(rx)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	now := time.Now()
	return &peer{grant: g, client: client, tx: sender, rx: receiver, queue: newQueue(), times: t, created: now, lastSeen: now, lastSent: now, ready: make(chan struct{}), done: make(chan struct{}), ctx: lifetime, cancel: cancel, write: write}, nil
}
func (p *peer) fail(err error) {
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.err = err
		p.assembly = reassembler{}
		p.mu.Unlock()
		p.cancel()
		p.queue.close()
		close(p.done)
		if p.onClose != nil {
			p.onClose(p)
		}
	})
}
func (p *peer) isReady() bool  { p.mu.Lock(); defer p.mu.Unlock(); return p.activated && !p.closed }
func (p *peer) failure() error { p.mu.Lock(); defer p.mu.Unlock(); return p.err }
func (p *peer) send(r record) error {
	p.mu.Lock()
	closed := p.closed
	address := p.address
	expired := !time.Now().Before(p.grant.ExpiresAt)
	p.mu.Unlock()
	if closed {
		return ErrClosed
	}
	if expired {
		return ErrExpired
	}
	if p.ctx.Err() != nil {
		return ErrClosed
	}
	packet, err := p.tx.seal(r)
	if err != nil {
		return err
	}
	if err = p.write(packet, address); err != nil {
		return errors.New("MorphWeft UDP send failed")
	}
	p.mu.Lock()
	p.lastSent = time.Now()
	p.mu.Unlock()
	return nil
}
func (p *peer) markReady() {
	p.readyOnce.Do(func() {
		p.mu.Lock()
		if p.closed {
			p.mu.Unlock()
			return
		}
		p.activated = true
		p.lastSeen = time.Now()
		p.mu.Unlock()
		if p.onReady != nil {
			p.onReady(p)
		}
		close(p.ready)
		go p.sender()
	})
}
func (p *peer) sender() {
	for {
		r, err := p.queue.next(p.ctx)
		if err != nil {
			return
		}
		if err = p.send(r); err != nil {
			p.fail(err)
			return
		}
		if p.onSent != nil {
			count := 0
			for _, f := range r.fragments {
				count += len(f.data)
			}
			p.onSent(count)
		}
	}
}

// All decoding and state changes for one peer are serialized. Address checks
// happen before decrypting records once the endpoint has been bound.
func (p *peer) handle(packet []byte, address netip.AddrPort) bool {
	address = canonicalAddress(address)
	p.mu.Lock()
	if p.closed || !time.Now().Before(p.grant.ExpiresAt) || (p.address.IsValid() && p.address != address) {
		p.mu.Unlock()
		return false
	}
	r, err := p.rx.unseal(packet)
	if err != nil {
		p.mu.Unlock()
		return false
	}
	var response *record
	ready := false
	closePeer := false
	switch r.kind {
	case openRecord:
		if p.client || (!p.activated && ((len(p.clientNonce) == 0 && !time.Now().Before(p.grant.ActivateBy)) || (len(p.clientNonce) > 0 && time.Since(p.created) > p.times.handshake))) {
			p.mu.Unlock()
			return false
		}
		if len(p.clientNonce) == 0 {
			p.address = address
			p.clientNonce = append([]byte(nil), r.body...)
			p.serverNonce = make([]byte, 16)
			_, _ = rand.Read(p.serverNonce)
			p.created = time.Now()
		} else if !bytes.Equal(p.clientNonce, r.body) {
			p.mu.Unlock()
			return false
		}
		response = &record{kind: challengeRecord, body: append(append([]byte(nil), p.clientNonce...), p.serverNonce...)}
	case challengeRecord:
		if !p.client || len(p.clientNonce) != 16 || !bytes.Equal(p.clientNonce, r.body[:16]) || (len(p.serverNonce) != 0 && !bytes.Equal(p.serverNonce, r.body[16:])) {
			p.mu.Unlock()
			return false
		}
		p.serverNonce = append([]byte(nil), r.body[16:]...)
		response = &record{kind: confirmRecord, body: append([]byte(nil), p.serverNonce...)}
	case confirmRecord:
		if p.client || len(p.serverNonce) != 16 || !bytes.Equal(p.serverNonce, r.body) {
			p.mu.Unlock()
			return false
		}
		if !p.activated && time.Since(p.created) > p.times.handshake {
			p.mu.Unlock()
			return false
		}
		response = &record{kind: readyRecord}
		ready = true
	case readyRecord:
		if !p.client || len(p.serverNonce) != 16 {
			p.mu.Unlock()
			return false
		}
		ready = true
	case dataRecord:
		if !p.activated {
			p.mu.Unlock()
			return false
		}
		for _, f := range r.fragments {
			data, err := p.assembly.add(f, time.Now())
			if errors.Is(err, ErrPacket) {
				p.mu.Unlock()
				return false
			}
			if data == nil {
				continue
			}
			source, destination, err := packetAddresses(data)
			if err != nil || (p.client && !leaseMatches(destination, p.grant)) || (!p.client && !leaseMatches(source, p.grant)) {
				p.mu.Unlock()
				return false
			}
			if p.deliver != nil {
				p.deliver(p, data)
			}
		}
	case pingRecord:
		if !p.activated {
			p.mu.Unlock()
			return false
		}
		response = &record{kind: pongRecord, body: r.body}
	case pongRecord:
		if !p.activated {
			p.mu.Unlock()
			return false
		}
	case closeRecord:
		closePeer = true
	default:
		p.mu.Unlock()
		return false
	}
	p.lastSeen = time.Now()
	p.mu.Unlock()
	if closePeer {
		p.fail(nil)
		return true
	}
	// Send before publishing readiness, so a failed READY transmission cannot
	// start forwarding packets. A repeated CONFIRM can still recover packet loss.
	if response != nil {
		if err := p.send(*response); err != nil {
			p.fail(err)
			return false
		}
	}
	if ready {
		p.markReady()
	}
	return true
}
func (p *peer) maintain(now time.Time) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	var fatal error
	if !now.Before(p.grant.ExpiresAt) {
		fatal = ErrExpired
	} else if !p.retireAt.IsZero() && !now.Before(p.retireAt) {
		fatal = ErrClosed
	} else if !p.activated {
		if (len(p.clientNonce) == 0 && !now.Before(p.grant.ActivateBy)) || (len(p.clientNonce) > 0 && now.Sub(p.created) >= p.times.handshake) {
			fatal = ErrHandshake
		}
	} else if now.Sub(p.lastSeen) >= p.times.liveness {
		fatal = ErrLiveness
	}
	ping := p.activated && now.Sub(p.lastSent) >= p.times.keepalive
	p.assembly.prune(now)
	p.mu.Unlock()
	if fatal != nil {
		p.fail(fatal)
		return
	}
	if ping {
		body := make([]byte, 8)
		_, _ = rand.Read(body)
		if err := p.send(record{kind: pingRecord, body: body}); err != nil {
			p.fail(err)
		}
	}
}
func (p *peer) activate(ctx context.Context) error {
	p.mu.Lock()
	p.clientNonce = make([]byte, 16)
	_, _ = rand.Read(p.clientNonce)
	p.created = time.Now()
	p.mu.Unlock()
	started := time.Now()
	next := 0
	timer := time.NewTicker(10 * time.Millisecond)
	defer timer.Stop()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if time.Since(started) >= p.times.handshake {
			p.fail(ErrHandshake)
			return ErrHandshake
		}
		if next < len(p.times.retries) && time.Since(started) >= p.times.retries[next] {
			p.mu.Lock()
			r := record{kind: openRecord, body: append([]byte(nil), p.clientNonce...)}
			if len(p.serverNonce) > 0 {
				r = record{kind: confirmRecord, body: append([]byte(nil), p.serverNonce...)}
			}
			p.mu.Unlock()
			if err := p.send(r); err != nil {
				p.fail(err)
				return err
			}
			next++
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := p.failure(); err != nil {
				return err
			}
			return ErrClosed
		case <-p.ready:
			return nil
		case <-timer.C:
		}
	}
}

func canonicalAddress(address netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(address.Addr().Unmap(), address.Port())
}

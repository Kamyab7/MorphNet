package morphweft

import (
	"context"
	"encoding/binary"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"
)

type traffic struct{ up, down atomic.Uint64 }
type queuedPacket struct {
	id       uint64
	data     []byte
	offset   int
	enqueued time.Time
}
type packetQueue struct {
	closed bool
	mu     sync.Mutex
	items  []queuedPacket
	nextID uint64
	wake   chan struct{}
}

func newQueue() *packetQueue { return &packetQueue{wake: make(chan struct{}, 1)} }
func (q *packetQueue) push(packet []byte) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return ErrClosed
	}
	if len(q.items) >= 256 {
		return ErrQueueFull
	}
	if q.nextID == ^uint64(0) {
		return ErrKeyLimit
	}
	q.nextID++
	q.items = append(q.items, queuedPacket{id: q.nextID, data: append([]byte(nil), packet...), enqueued: time.Now()})
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return nil
}
func (q *packetQueue) next(ctx context.Context) (record, error) {
	for {
		if ctx.Err() != nil {
			return record{}, ctx.Err()
		}
		q.mu.Lock()
		total := 0
		for _, p := range q.items {
			total += len(p.data) - p.offset
		}
		delay := time.Duration(0)
		if len(q.items) > 0 {
			delay = time.Until(q.items[0].enqueued.Add(time.Millisecond))
		}
		if len(q.items) > 0 && (len(q.items) >= 8 || total >= 1168 || delay <= 0) {
			n := min(8, len(q.items))
			budget := MaxDatagram - 40 - 8 - 16*n
			quota := budget / n
			lengths := make([]int, n)
			for i := range n {
				lengths[i] = min(len(q.items[i].data)-q.items[i].offset, quota)
				budget -= lengths[i]
			}
			for i := range n {
				extra := min(len(q.items[i].data)-q.items[i].offset-lengths[i], budget)
				lengths[i] += extra
				budget -= extra
			}
			selected := append([]queuedPacket(nil), q.items[:n]...)
			q.items = append(q.items[:0], q.items[n:]...)
			r := record{kind: dataRecord}
			for i, p := range selected {
				count := lengths[i]
				r.fragments = append(r.fragments, fragment{id: p.id, total: uint16(len(p.data)), offset: uint16(p.offset), data: p.data[p.offset : p.offset+count]})
				p.offset += count
				if p.offset < len(p.data) {
					q.items = append(q.items, p)
				}
			}
			q.mu.Unlock()
			return r, nil
		}
		q.mu.Unlock()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return record{}, ctx.Err()
			case <-q.wake:
				timer.Stop()
			case <-timer.C:
			}
		} else {
			select {
			case <-ctx.Done():
				return record{}, ctx.Err()
			case <-q.wake:
			}
		}
	}
}

type assembly struct {
	total          uint16
	data, coverage []byte
	count, charge  int
	created        time.Time
	poisoned       bool
}
type reassembler struct {
	packets   map[uint64]*assembly
	allocated int
}

func (r *reassembler) prune(now time.Time) {
	for id, p := range r.packets {
		if now.Sub(p.created) >= 250*time.Millisecond {
			r.allocated -= p.charge
			delete(r.packets, id)
		}
	}
}
func (r *reassembler) add(f fragment, now time.Time) ([]byte, error) {
	r.prune(now)
	if f.id == 0 || f.total < 20 || f.total > MTU || len(f.data) == 0 || int(f.offset)+len(f.data) > int(f.total) {
		return nil, ErrPacket
	}
	if r.packets == nil {
		r.packets = make(map[uint64]*assembly)
	}
	p := r.packets[f.id]
	if p == nil {
		charge := int(f.total) + (int(f.total)+7)/8 + 128
		if len(r.packets) >= 64 || r.allocated+charge > 256*1024 {
			return nil, ErrQueueFull
		}
		p = &assembly{total: f.total, data: make([]byte, f.total), coverage: make([]byte, (int(f.total)+7)/8), created: now, charge: charge}
		r.packets[f.id] = p
		r.allocated += charge
	}
	poison := func() {
		if !p.poisoned {
			r.allocated -= p.charge - 128
			p.charge = 128
			p.data = nil
			p.coverage = nil
			p.poisoned = true
		}
	}
	if p.poisoned || p.total != f.total {
		poison()
		return nil, ErrPacket
	}
	for i := int(f.offset); i < int(f.offset)+len(f.data); i++ {
		if p.coverage[i/8]&(1<<uint(i%8)) != 0 {
			poison()
			return nil, ErrPacket
		}
	}
	copy(p.data[int(f.offset):], f.data)
	for i := int(f.offset); i < int(f.offset)+len(f.data); i++ {
		p.coverage[i/8] |= 1 << uint(i%8)
	}
	p.count += len(f.data)
	if p.count != int(p.total) {
		return nil, nil
	}
	packet := p.data
	r.allocated -= p.charge
	delete(r.packets, f.id)
	if _, _, err := packetAddresses(packet); err != nil {
		return nil, err
	}
	return packet, nil
}
func packetAddresses(packet []byte) (netip.Addr, netip.Addr, error) {
	if len(packet) < 20 || len(packet) > MTU {
		return netip.Addr{}, netip.Addr{}, ErrPacket
	}
	switch packet[0] >> 4 {
	case 4:
		header := int(packet[0]&15) * 4
		if header < 20 || header > len(packet) || int(binary.BigEndian.Uint16(packet[2:4])) != len(packet) {
			return netip.Addr{}, netip.Addr{}, ErrPacket
		}
		var sum uint32
		for i := 0; i < header; i += 2 {
			sum += uint32(binary.BigEndian.Uint16(packet[i : i+2]))
		}
		for sum>>16 != 0 {
			sum = (sum & 65535) + (sum >> 16)
		}
		if uint16(sum) != 65535 {
			return netip.Addr{}, netip.Addr{}, ErrPacket
		}
		return netip.AddrFrom4([4]byte(packet[12:16])), netip.AddrFrom4([4]byte(packet[16:20])), nil
	case 6:
		if len(packet) < 40 || int(binary.BigEndian.Uint16(packet[4:6]))+40 != len(packet) {
			return netip.Addr{}, netip.Addr{}, ErrPacket
		}
		return netip.AddrFrom16([16]byte(packet[8:24])), netip.AddrFrom16([16]byte(packet[24:40])), nil
	default:
		return netip.Addr{}, netip.Addr{}, ErrPacket
	}
}
func leaseMatches(address netip.Addr, g Grant) bool {
	return address.String() == g.IPv4 || address.String() == g.IPv6
}

func (q *packetQueue) close() { q.mu.Lock(); q.closed = true; q.items = nil; q.mu.Unlock() }

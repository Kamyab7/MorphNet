package morphweft

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
	"time"
)

func ipPacket(version, size int, source, destination string) []byte {
	p := make([]byte, size)
	for i := range p {
		p[i] = byte(i)
	}
	if version == 4 {
		p[0] = 0x45
		p[1] = 0
		binary.BigEndian.PutUint16(p[2:], uint16(size))
		clear(p[4:8])
		p[8] = 64
		p[9] = 17
		clear(p[10:12])
		a := netip.MustParseAddr(source).As4()
		b := netip.MustParseAddr(destination).As4()
		copy(p[12:], a[:])
		copy(p[16:], b[:])
		var sum uint32
		for i := 0; i < 20; i += 2 {
			sum += uint32(binary.BigEndian.Uint16(p[i : i+2]))
		}
		for sum>>16 != 0 {
			sum = (sum & 65535) + (sum >> 16)
		}
		binary.BigEndian.PutUint16(p[10:], ^uint16(sum))
	} else {
		p[0] = 0x60
		clear(p[1:4])
		binary.BigEndian.PutUint16(p[4:], uint16(size-40))
		p[6] = 17
		p[7] = 64
		a := netip.MustParseAddr(source).As16()
		b := netip.MustParseAddr(destination).As16()
		copy(p[8:], a[:])
		copy(p[24:], b[:])
	}
	return p
}
func TestFragmentRoundTripAndQueueLimit(t *testing.T) {
	q := newQueue()
	packet := ipPacket(6, MTU, "fd53:4d4e:1::2", "2001:4860:4860::8888")
	if err := q.push(packet); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	r := reassembler{}
	first, err := q.next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	second, err := q.next(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.fragments) != 1 || len(first.fragments[0].data) != 1168 {
		t.Fatal("unexpected fragmentation")
	}
	if got, err := r.add(second.fragments[0], time.Now()); err != nil || got != nil {
		t.Fatal("premature completion", err)
	}
	got, err := r.add(first.fragments[0], time.Now())
	if err != nil || !bytes.Equal(got, packet) {
		t.Fatal("reordered round trip failed", err)
	}
	for range 256 {
		if err := q.push(packet); err != nil {
			t.Fatal(err)
		}
	}
	if !errors.Is(q.push(packet), ErrQueueFull) {
		t.Fatal("unbounded queue")
	}
}
func TestReassemblyBoundsOverlapAndExpiry(t *testing.T) {
	now := time.Now()
	r := reassembler{}
	for id := uint64(1); id <= 64; id++ {
		if _, err := r.add(fragment{id: id, total: MTU, data: []byte{1}}, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.add(fragment{id: 65, total: MTU, data: []byte{1}}, now); !errors.Is(err, ErrQueueFull) {
		t.Fatal("unbounded entries")
	}
	if r.allocated > 256*1024 {
		t.Fatal("unbounded memory")
	}
	if _, err := r.add(fragment{id: 1, total: MTU, data: []byte{1}}, now); !errors.Is(err, ErrPacket) {
		t.Fatal("overlap accepted")
	}
	if _, err := r.add(fragment{id: 2, total: MTU - 1, offset: 1, data: []byte{1}}, now); !errors.Is(err, ErrPacket) {
		t.Fatal("conflicting total accepted")
	}
	r.prune(now.Add(250 * time.Millisecond))
	if r.allocated != 0 || len(r.packets) != 0 {
		t.Fatal("expiry leaked memory")
	}
	for _, f := range []fragment{{id: 1, total: MTU + 1, data: []byte{1}}, {id: 0, total: 40, data: []byte{1}}, {id: 1, total: 40, offset: 40, data: []byte{1}}} {
		if _, err := r.add(f, now); err == nil {
			t.Fatal("invalid fragment accepted")
		}
	}
}
func TestIPValidation(t *testing.T) {
	for _, p := range [][]byte{ipPacket(4, MTU, "10.89.0.2", "8.8.8.8"), ipPacket(6, MTU, "fd53:4d4e:1::2", "2001:4860:4860::8888")} {
		if _, _, err := packetAddresses(p); err != nil {
			t.Fatal(err)
		}
		p[0] = 0
		if _, _, err := packetAddresses(p); err == nil {
			t.Fatal("invalid IP version accepted")
		}
	}
}
func FuzzReassembly(f *testing.F) {
	f.Add(uint64(1), uint16(1280), uint16(0), []byte{1})
	f.Fuzz(func(t *testing.T, id uint64, total, offset uint16, data []byte) {
		if len(data) > 2000 {
			return
		}
		r := reassembler{}
		_, _ = r.add(fragment{id: id, total: total, offset: offset, data: data}, time.Now())
		if r.allocated > 256*1024 || len(r.packets) > 64 {
			t.Fatal("resource limit exceeded")
		}
	})
}

package morphweft

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/binary"
	"io"
	"sync"
)

type recordType byte

const (
	dataRecord recordType = iota
	openRecord
	challengeRecord
	confirmRecord
	readyRecord
	pingRecord
	pongRecord
	closeRecord
)

var buckets = []int{128, 256, 512, 768, 1024, 1232}

type fragment struct {
	id            uint64
	total, offset uint16
	data          []byte
}
type record struct {
	kind      recordType
	counter   uint64
	fragments []fragment
	body      []byte
}
type codec struct {
	random  io.Reader
	mu      sync.Mutex
	aead    cipher.AEAD
	tag     [16]byte
	prefix  [4]byte
	counter uint64
	replay  replayWindow
}

func newCodec(d Direction) (*codec, error) {
	key, err := decodeSecret(d.Key, 32)
	if err != nil {
		return nil, err
	}
	prefix, err := decodeSecret(d.NoncePrefix, 4)
	if err != nil {
		return nil, err
	}
	tag, err := decodeSecret(d.RoutingTag, 16)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, ErrConfig
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrConfig
	}
	c := &codec{aead: aead, random: rand.Reader}
	copy(c.tag[:], tag)
	copy(c.prefix[:], prefix)
	return c, nil
}

func (c *codec) sent() uint64 { c.mu.Lock(); defer c.mu.Unlock(); return c.counter }
func nonce(prefix [4]byte, counter uint64) []byte {
	n := make([]byte, 12)
	copy(n, prefix[:])
	binary.BigEndian.PutUint64(n[4:], counter)
	return n
}
func bodySize(r record) (int, error) {
	if r.kind > closeRecord {
		return 0, ErrRecord
	}
	if r.kind != dataRecord {
		sizes := map[recordType]int{openRecord: 16, challengeRecord: 32, confirmRecord: 16, readyRecord: 0, pingRecord: 8, pongRecord: 8, closeRecord: 0}
		if len(r.fragments) != 0 || len(r.body) != sizes[r.kind] {
			return 0, ErrRecord
		}
		return len(r.body), nil
	}
	if len(r.body) != 0 || len(r.fragments) < 1 || len(r.fragments) > 8 {
		return 0, ErrRecord
	}
	size := len(r.fragments) * 16
	for _, f := range r.fragments {
		if f.id == 0 || f.total < 20 || f.total > MTU || len(f.data) == 0 || int(f.offset)+len(f.data) > int(f.total) {
			return 0, ErrRecord
		}
		size += len(f.data)
	}
	return size, nil
}
func (c *codec) seal(r record) ([]byte, error) {
	body, err := bodySize(r)
	if err != nil {
		return nil, err
	}
	length := 8 + body
	size := 0
	for _, n := range buckets {
		if length+40 <= n {
			size = n
			break
		}
	}
	if r.kind == openRecord || r.kind == challengeRecord {
		size = MaxDatagram
	}
	if size == 0 || length+40 > size {
		return nil, ErrRecord
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.counter >= HardRecordLimit {
		return nil, ErrKeyLimit
	}
	sequence := c.counter
	c.counter++
	plain := make([]byte, size-40)
	if _, err := io.ReadFull(c.random, plain); err != nil {
		return nil, ErrRecord
	}
	plain[0] = byte(r.kind)
	plain[1] = byte(len(r.fragments))
	binary.BigEndian.PutUint16(plain[2:4], uint16(length))
	clear(plain[4:8])
	if r.kind == dataRecord {
		offset := 8
		parts := make([][]byte, len(r.fragments))
		for i, f := range r.fragments {
			binary.BigEndian.PutUint64(plain[offset:], f.id)
			binary.BigEndian.PutUint16(plain[offset+8:], f.total)
			binary.BigEndian.PutUint16(plain[offset+10:], f.offset)
			binary.BigEndian.PutUint16(plain[offset+12:], uint16(len(f.data)))
			clear(plain[offset+14 : offset+16])
			parts[i] = f.data
			offset += 16
		}
		weave(plain[offset:length], parts, sequence, false)
	} else {
		copy(plain[8:], r.body)
	}
	header := make([]byte, 24, size)
	copy(header, c.tag[:])
	binary.BigEndian.PutUint64(header[16:], sequence)
	return c.aead.Seal(header, nonce(c.prefix, sequence), plain, header), nil
}
func (c *codec) unseal(packet []byte) (record, error) {
	var r record
	validSize := false
	for _, size := range buckets {
		if len(packet) == size {
			validSize = true
			break
		}
	}
	if !validSize || subtle.ConstantTimeCompare(packet[:16], c.tag[:]) != 1 {
		return r, ErrRecord
	}
	sequence := binary.BigEndian.Uint64(packet[16:24])
	if sequence >= HardRecordLimit {
		return r, ErrRecord
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.replay.seen(sequence) {
		return r, ErrReplay
	}
	plain, err := c.aead.Open(nil, nonce(c.prefix, sequence), packet[24:], packet[:24])
	if err != nil {
		return r, ErrRecord
	}
	r.kind = recordType(plain[0])
	r.counter = sequence
	n := int(plain[1])
	length := int(binary.BigEndian.Uint16(plain[2:4]))
	if length < 8 || length > len(plain) || binary.BigEndian.Uint32(plain[4:8]) != 0 || r.kind > closeRecord {
		return record{}, ErrRecord
	}
	if r.kind == dataRecord {
		if n < 1 || n > 8 || length < 8+16*n {
			return record{}, ErrRecord
		}
		offset := 8
		sum := 0
		parts := make([][]byte, n)
		for range n {
			f := fragment{id: binary.BigEndian.Uint64(plain[offset:]), total: binary.BigEndian.Uint16(plain[offset+8:]), offset: binary.BigEndian.Uint16(plain[offset+10:])}
			count := int(binary.BigEndian.Uint16(plain[offset+12:]))
			if count < 1 || f.id == 0 || f.total < 20 || f.total > MTU || int(f.offset)+count > int(f.total) || binary.BigEndian.Uint16(plain[offset+14:]) != 0 {
				return record{}, ErrRecord
			}
			f.data = make([]byte, count)
			parts[len(r.fragments)] = f.data
			r.fragments = append(r.fragments, f)
			sum += count
			offset += 16
		}
		if offset+sum != length {
			return record{}, ErrRecord
		}
		weave(plain[offset:length], parts, sequence, true)
	} else {
		if n != 0 {
			return record{}, ErrRecord
		}
		r.body = append([]byte(nil), plain[8:length]...)
		if _, err := bodySize(r); err != nil {
			return record{}, ErrRecord
		}
		expected := 128
		if r.kind == openRecord || r.kind == challengeRecord {
			expected = MaxDatagram
		}
		if len(packet) != expected {
			return record{}, ErrRecord
		}
	}
	c.replay.accept(sequence)
	return r, nil
}
func weave(body []byte, parts [][]byte, counter uint64, decode bool) {
	maxLen := 0
	for _, p := range parts {
		if len(p) > maxLen {
			maxLen = len(p)
		}
	}
	offset := 0
	n := len(parts)
	for column := 0; column < maxLen; column++ {
		for step := 0; step < n; step++ {
			i := (step + column + int(counter%uint64(n))) % n
			if column < len(parts[i]) {
				if decode {
					parts[i][column] = body[offset]
				} else {
					body[offset] = parts[i][column]
				}
				offset++
			}
		}
	}
}

// A circular bitmap avoids shifts proportional to a received counter jump.
type replayWindow struct {
	initialized bool
	highest     uint64
	bits        [32]uint64
}

func (w *replayWindow) seen(n uint64) bool {
	if !w.initialized || n > w.highest {
		return false
	}
	if w.highest-n >= 2048 {
		return true
	}
	return w.bits[(n%2048)/64]&(uint64(1)<<(n%64)) != 0
}
func (w *replayWindow) accept(n uint64) {
	if !w.initialized {
		w.initialized = true
		w.highest = n
	} else if n > w.highest {
		if n-w.highest >= 2048 {
			clear(w.bits[:])
		} else {
			for x := w.highest + 1; x <= n; x++ {
				w.bits[(x%2048)/64] &= ^(uint64(1) << (x % 64))
			}
		}
		w.highest = n
	}
	w.bits[(n%2048)/64] |= uint64(1) << (n % 64)
}

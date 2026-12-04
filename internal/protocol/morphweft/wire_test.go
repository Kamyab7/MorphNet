package morphweft

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"testing"
)

type zeroReader struct{}

func (zeroReader) Read(b []byte) (int, error) { clear(b); return len(b), nil }
func testDirection() Direction {
	encode := func(b byte, n int) string { return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{b}, n)) }
	return Direction{Key: encode(0x11, 32), NoncePrefix: encode(0x22, 4), RoutingTag: encode(0x33, 16)}
}
func testCodec(t testing.TB) *codec {
	t.Helper()
	c, err := newCodec(testDirection())
	if err != nil {
		t.Fatal(err)
	}
	c.random = zeroReader{}
	return c
}
func testRecord() record {
	return record{kind: dataRecord, fragments: []fragment{{id: 1, total: 20, data: []byte("ABC")}, {id: 2, total: 20, data: []byte("123")}}}
}
func TestWeavingVectors(t *testing.T) {
	cases := []struct {
		parts    []string
		counter  uint64
		expected string
	}{{[]string{"ABC", "123"}, 0, "A12BC3"}, {[]string{"ABC", "123"}, 1, "1AB23C"}, {[]string{"ABC", "1"}, 0, "A1BC"}, {[]string{"abc"}, 99, "abc"}}
	for _, tc := range cases {
		parts := make([][]byte, len(tc.parts))
		total := 0
		for i, p := range tc.parts {
			parts[i] = []byte(p)
			total += len(p)
		}
		body := make([]byte, total)
		weave(body, parts, tc.counter, false)
		if string(body) != tc.expected {
			t.Fatalf("got %q want %q", body, tc.expected)
		}
		decoded := make([][]byte, len(parts))
		for i, p := range parts {
			decoded[i] = make([]byte, len(p))
		}
		weave(body, decoded, tc.counter, true)
		for i := range parts {
			if !bytes.Equal(decoded[i], parts[i]) {
				t.Fatal("unequal-length inverse failed")
			}
		}
	}
}
func TestGoldenRecord(t *testing.T) {
	tx := testCodec(t)
	packet, err := tx.seal(testRecord())
	if err != nil {
		t.Fatal(err)
	}
	const golden = "333333333333333333333333333333330000000000000000fc06eb96b1d6821b2a7f96b71334a79b78313646564bba16c40ba90526af6667b452a2fc5946bbba275d0c4d58c9390a01ef39e7ed32194e6d8fe045dee0cfefeda9d2978beff9aca4e38c5f97f24c2ce38db86dc6512cae6e419ffc64165413d228af2da026e007"
	if hex.EncodeToString(packet) != golden {
		t.Fatal("wire vector changed")
	}
	if len(packet) != 128 {
		t.Fatal("wrong size")
	}
	r, err := testCodec(t).unseal(packet)
	if err != nil || len(r.fragments) != 2 || string(r.fragments[0].data) != "ABC" || string(r.fragments[1].data) != "123" {
		t.Fatal("bad round trip", err)
	}
}
func TestAuthenticationBeforeReplayAndMalformedRecords(t *testing.T) {
	packet, _ := testCodec(t).seal(testRecord())
	rx := testCodec(t)
	for _, offset := range []int{0, 16, 24, 80, 127} {
		bad := bytes.Clone(packet)
		bad[offset] ^= 1
		if _, err := rx.unseal(bad); err == nil {
			t.Fatal("tampering accepted")
		}
	}
	for _, length := range []int{0, 16, 24, 40, 127, 129, 1233} {
		if _, err := rx.unseal(make([]byte, length)); err == nil {
			t.Fatal("bad size accepted")
		}
	}
	if _, err := rx.unseal(packet); err != nil {
		t.Fatal("tampering changed replay window", err)
	}
	if _, err := rx.unseal(packet); !errors.Is(err, ErrReplay) {
		t.Fatal("duplicate accepted", err)
	}
	for _, kind := range []recordType{openRecord, challengeRecord, confirmRecord, readyRecord, pingRecord, pongRecord, closeRecord} {
		sizes := map[recordType]int{openRecord: 16, challengeRecord: 32, confirmRecord: 16, readyRecord: 0, pingRecord: 8, pongRecord: 8, closeRecord: 0}
		tx := testCodec(t)
		packet, err := tx.seal(record{kind: kind, body: make([]byte, sizes[kind])})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = testCodec(t).unseal(packet); err != nil {
			t.Fatal(err)
		}
	}
	// Correctly authenticated but malformed inner headers must be rejected.
	c := testCodec(t)
	header := make([]byte, 24)
	copy(header, c.tag[:])
	plain := make([]byte, 88)
	plain[0] = 255
	binary.BigEndian.PutUint16(plain[2:], 8)
	invalid := c.aead.Seal(header, nonce(c.prefix, 0), plain, header)
	if _, err := testCodec(t).unseal(invalid); !errors.Is(err, ErrRecord) {
		t.Fatal("unknown type accepted")
	}
}
func TestNonceUniquenessAndHardLimit(t *testing.T) {
	c := testCodec(t)
	var wg sync.WaitGroup
	values := make(chan uint64, 100)
	for range 100 {
		wg.Go(func() {
			p, err := c.seal(record{kind: pingRecord, body: make([]byte, 8)})
			if err != nil {
				t.Error(err)
				return
			}
			values <- binary.BigEndian.Uint64(p[16:24])
		})
	}
	wg.Wait()
	close(values)
	seen := map[uint64]bool{}
	for n := range values {
		if seen[n] {
			t.Fatal("nonce reused")
		}
		seen[n] = true
	}
	if len(seen) != 100 {
		t.Fatal("missing records")
	}
	c.counter = HardRecordLimit - 1
	if _, err := c.seal(record{kind: readyRecord}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.seal(record{kind: readyRecord}); !errors.Is(err, ErrKeyLimit) {
		t.Fatal("hard limit ignored")
	}
}
func TestReplayWindow(t *testing.T) {
	var w replayWindow
	for _, n := range []uint64{3, 1, 2, 2049, 2048, 5000} {
		if w.seen(n) {
			t.Fatal("fresh counter rejected")
		}
		w.accept(n)
		if !w.seen(n) {
			t.Fatal("duplicate not tracked")
		}
	}
	if !w.seen(1) || !w.seen(2049) {
		t.Fatal("stale counter accepted")
	}
}
func TestGrantFormattingRedacts(t *testing.T) {
	g := Grant{C2S: testDirection(), S2C: testDirection()}
	for _, value := range []any{g, g.C2S, &g} {
		for _, format := range []string{"%v", "%+v", "%#v"} {
			if bytes.Contains([]byte(fmt.Sprintf(format, value)), []byte(g.C2S.Key)) {
				t.Fatal("key exposed")
			}
		}
	}
}
func FuzzDecode(f *testing.F) {
	c, _ := newCodec(testDirection())
	packet, _ := c.seal(testRecord())
	f.Add(packet)
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		rx := testCodec(t)
		r, err := rx.unseal(data)
		if err == nil {
			if _, err := bodySize(r); err != nil {
				t.Fatal("decoder accepted malformed record")
			}
		}
	})
}

// Authenticated-input fuzzing reaches the inner parser rather than mostly
// stopping at the AEAD check. Reused fixture keys/nonces never leave this test.
func FuzzAuthenticatedRecord(f *testing.F) {
	c, _ := newCodec(testDirection())
	packet, _ := c.seal(testRecord())
	plain, _ := c.aead.Open(nil, nonce(c.prefix, 0), packet[24:], packet[:24])
	f.Add(plain)
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > MaxDatagram-40 {
			return
		}
		size := 128
		for _, candidate := range buckets {
			if len(input)+40 <= candidate {
				size = candidate
				break
			}
		}
		c := testCodec(t)
		header := make([]byte, 24)
		copy(header, c.tag[:])
		body := make([]byte, size-40)
		copy(body, input)
		packet := c.aead.Seal(header, nonce(c.prefix, 0), body, header)
		r, err := c.unseal(packet)
		if err == nil {
			if _, err = bodySize(r); err != nil {
				t.Fatal("malformed authenticated record accepted")
			}
		}
	})
}

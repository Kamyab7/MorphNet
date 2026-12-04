package morphweft

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func startServer(t testing.TB, f Factory) *serverSession {
	t.Helper()
	data, _ := json.Marshal(ServerConfig{Listen: "127.0.0.1:0"})
	session, err := f.NewServer().Start(context.Background(), data)
	if err != nil {
		t.Fatal(err)
	}
	s := session.(*serverSession)
	t.Cleanup(func() { s.Close() })
	return s
}
func grantFor(t testing.TB, s *serverSession, owner string) (json.RawMessage, Grant) {
	t.Helper()
	raw, err := s.NewClientConfig(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	g, err := parseGrant(raw, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return raw, g
}
func connectClient(t testing.TB, f Factory, raw json.RawMessage) *connection {
	t.Helper()
	session, err := f.NewClient().Connect(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	c := session.(*connection)
	t.Cleanup(func() { c.Close() })
	return c
}
func waitUntil(t testing.TB, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition did not become true")
}
func TestUDPIPv4AndIPv6RoundTrip(t *testing.T) {
	f := Factory{}
	s := startServer(t, f)
	raw, g := grantFor(t, s, "alice")
	c := connectClient(t, f, raw)
	for _, version := range []int{4, 6} {
		source, destination := g.IPv4, "8.8.8.8"
		if version == 6 {
			source, destination = g.IPv6, "2001:4860:4860::8888"
		}
		packet := ipPacket(version, MTU, source, destination)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := c.WritePacket(ctx, packet); err != nil {
			t.Fatal(err)
		}
		received, err := s.ReadPacket(ctx)
		if err != nil || received.ClientID != "alice" || !bytes.Equal(received.Data, packet) {
			t.Fatal("upstream failed", err)
		}
		reply := ipPacket(version, MTU, destination, source)
		if err = s.WritePacket(ctx, "alice", reply); err != nil {
			t.Fatal(err)
		}
		got, err := c.ReadPacket(ctx)
		if err != nil || !bytes.Equal(got, reply) {
			t.Fatal("downstream failed", err)
		}
		cancel()
	}
	waitUntil(t, func() bool { return c.Stats().UploadedBytes == 2*MTU && s.Stats().UploadedBytes == 2*MTU })
	if c.Stats().DownloadedBytes != 2*MTU || s.Stats().DownloadedBytes != 2*MTU {
		t.Fatal("padding counted as payload")
	}
	if err := c.WritePacket(context.Background(), ipPacket(4, 40, "10.89.0.99", "8.8.8.8")); !errors.Is(err, ErrPacket) {
		t.Fatal("spoofed source accepted")
	}
	if err := s.WritePacket(context.Background(), "alice", ipPacket(4, 40, "8.8.8.8", "10.89.0.99")); !errors.Is(err, ErrPacket) {
		t.Fatal("wrong destination accepted")
	}
}
func TestBatchingDoesNotRequireGlobalOrdering(t *testing.T) {
	f := Factory{}
	s := startServer(t, f)
	raw, g := grantFor(t, s, "alice")
	c := connectClient(t, f, raw)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for n := range 64 {
		packet := ipPacket(4, 40+n, g.IPv4, "8.8.8.8")
		packet[len(packet)-1] = byte(n)
		if err := c.WritePacket(ctx, packet); err != nil {
			t.Fatal(err)
		}
	}
	seen := map[byte]bool{}
	for range 64 {
		p, err := s.ReadPacket(ctx)
		if err != nil {
			t.Fatal(err)
		}
		seen[p.Data[len(p.Data)-1]] = true
	}
	if len(seen) != 64 {
		t.Fatal("batch lost packets")
	}
}
func fastTiming() *timing {
	t := defaults()
	t.activation = 700 * time.Millisecond
	t.handshake = 200 * time.Millisecond
	t.retries = []time.Duration{0, 20 * time.Millisecond, 60 * time.Millisecond, 140 * time.Millisecond}
	t.keyLife = 3 * time.Second
	t.renewAfter = time.Second
	t.grace = 60 * time.Millisecond
	t.keepalive = 100 * time.Millisecond
	t.liveness = 600 * time.Millisecond
	t.tick = 5 * time.Millisecond
	return t
}
func TestPendingReplacementRevocationAndExpiry(t *testing.T) {
	f := Factory{times: fastTiming()}
	s := startServer(t, f)
	old, _ := grantFor(t, s, "alice")
	fresh, g := grantFor(t, s, "alice")
	if _, err := f.NewClient().Connect(context.Background(), old); !errors.Is(err, ErrHandshake) {
		t.Fatal("superseded grant activated", err)
	}
	c := connectClient(t, f, fresh)
	if err := s.RevokeClient("alice"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, func() bool {
		select {
		case <-c.Done():
			return true
		default:
			return false
		}
	})
	if c.Err() == nil {
		t.Fatal("revoked data plane not detected")
	}
	if _, err := parseGrant(fresh, g.ExpiresAt); !errors.Is(err, ErrExpired) {
		t.Fatal("expired grant accepted")
	}
	s.mu.Lock()
	count := len(s.routes)
	s.mu.Unlock()
	if count != 0 {
		t.Fatal("revocation leaked routes")
	}
}
func TestAutomaticRenewalPreservesLeaseAndFreshKeys(t *testing.T) {
	times := fastTiming()
	times.softLimit = 3
	f := Factory{times: times}
	s := startServer(t, f)
	raw, g := grantFor(t, s, "alice")
	driver := f.NewClient()
	driver.(*client).SetConfigRenewer(func(ctx context.Context) (json.RawMessage, error) { return s.NewClientConfig(ctx, "alice") })
	session, err := driver.Connect(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	c := session.(*connection)
	defer c.Close()
	for range 2 {
		if err := c.WritePacket(context.Background(), ipPacket(4, MTU, g.IPv4, "8.8.8.8")); err != nil {
			t.Fatal(err)
		}
	}
	var renewed Grant
	waitUntil(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); renewed = c.current.grant; return renewed.ID != g.ID })
	if renewed.C2S.Key == g.C2S.Key || renewed.S2C.Key == g.S2C.Key || renewed.C2S.RoutingTag == g.C2S.RoutingTag || renewed.IPv4 != g.IPv4 || renewed.IPv6 != g.IPv6 {
		t.Fatal("unsafe renewal")
	}
	waitUntil(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.routes) == 1 })
	if err := c.WritePacket(context.Background(), ipPacket(6, 80, g.IPv6, "2001:4860:4860::8888")); err != nil {
		t.Fatal(err)
	}
}
func TestActivationCancellationAndServerLoss(t *testing.T) {
	f := Factory{times: fastTiming()}
	s := startServer(t, f)
	raw, _ := grantFor(t, s, "alice")
	sink, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sink.Close()
	var g Grant
	_ = json.Unmarshal(raw, &g)
	g.Endpoint = sink.LocalAddr().String()
	raw, _ = json.Marshal(g)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := f.NewClient().Connect(ctx, raw); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("activation ignored cancellation", err)
	}
	raw, _ = grantFor(t, s, "bob")
	c := connectClient(t, f, raw)
	s.Close()
	waitUntil(t, func() bool {
		select {
		case <-c.Done():
			return true
		default:
			return false
		}
	})
}
func TestSourceAddressPinning(t *testing.T) {
	s := startServer(t, Factory{})
	raw, g := grantFor(t, s, "alice")
	c := connectClient(t, Factory{}, raw)
	c.mu.Lock()
	p := c.current
	c.mu.Unlock()
	forged, _ := p.tx.seal(record{kind: pingRecord, body: make([]byte, 8)})
	rogue, err := net.Dial("udp", g.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer rogue.Close()
	_ = rogue.SetDeadline(time.Now().Add(50 * time.Millisecond))
	_, _ = rogue.Write(forged)
	if _, err := rogue.Read(make([]byte, MaxDatagram)); err == nil {
		t.Fatal("reply sent to changed source address")
	}
}

// relay permits transport faults without changing cryptographic code.
func relay(t testing.TB, server string, hook func(bool, []byte) [][]byte) string {
	t.Helper()
	upstream, err := net.ResolveUDPAddr("udp", server)
	if err != nil {
		t.Fatal(err)
	}
	socket, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socket.Close() })
	go func() {
		buffer := make([]byte, MaxDatagram+1)
		var clientAddress netip.AddrPort
		for {
			n, address, err := socket.ReadFromUDPAddrPort(buffer)
			if err != nil {
				return
			}
			address = canonicalAddress(address)
			fromClient := address != canonicalAddress(upstream.AddrPort())
			destination := canonicalAddress(upstream.AddrPort())
			if fromClient {
				clientAddress = address
			} else {
				destination = clientAddress
			}
			if !destination.IsValid() {
				continue
			}
			packet := bytes.Clone(buffer[:n])
			packets := hook(fromClient, packet)
			for _, out := range packets {
				_, _ = socket.WriteToUDPAddrPort(out, destination)
			}
		}
	}()
	return socket.LocalAddr().String()
}
func TestHandshakeLossDuplicationAndNonceRetries(t *testing.T) {
	f := Factory{times: fastTiming()}
	s := startServer(t, f)
	raw, g := grantFor(t, s, "alice")
	var mu sync.Mutex
	seen := map[uint64]bool{}
	first := true
	g.Endpoint = relay(t, g.Endpoint, func(client bool, p []byte) [][]byte {
		if client {
			counter := uint64(0)
			for _, b := range p[16:24] {
				counter = counter<<8 | uint64(b)
			}
			mu.Lock()
			if seen[counter] {
				t.Error("retry reused counter")
			}
			seen[counter] = true
			mu.Unlock()
			if first {
				first = false
				return nil
			}
		}
		return [][]byte{p, p}
	})
	raw, _ = json.Marshal(g)
	_ = connectClient(t, f, raw)
}
func TestReorderingAndLossDoNotBlockOtherPackets(t *testing.T) {
	for _, loss := range []bool{false, true} {
		t.Run(map[bool]string{false: "reorder", true: "loss"}[loss], func(t *testing.T) {
			f := Factory{}
			s := startServer(t, f)
			raw, g := grantFor(t, s, "alice")
			var active atomic.Bool
			var first []byte
			handled := false
			g.Endpoint = relay(t, g.Endpoint, func(client bool, p []byte) [][]byte {
				if client && active.Load() && !handled {
					if first == nil {
						first = p
						return nil
					}
					handled = true
					if loss {
						return [][]byte{p}
					}
					return [][]byte{p, first, p}
				}
				return [][]byte{p}
			})
			raw, _ = json.Marshal(g)
			c := connectClient(t, f, raw)
			active.Store(true)
			packet := ipPacket(4, MTU, g.IPv4, "8.8.8.8")
			if err := c.WritePacket(context.Background(), packet); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
			received, err := s.ReadPacket(ctx)
			cancel()
			if !loss {
				if err != nil || !bytes.Equal(received.Data, packet) {
					t.Fatal("reordering failed", err)
				}
			} else {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal("lost packet unexpectedly complete", err)
				}
				next := ipPacket(4, 40, g.IPv4, "8.8.8.8")
				if err := c.WritePacket(context.Background(), next); err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				got, err := s.ReadPacket(ctx)
				if err != nil || !bytes.Equal(got.Data, next) {
					t.Fatal("loss caused global ordering stall", err)
				}
			}
		})
	}
}
func TestServerLimitsAndConfigValidation(t *testing.T) {
	for _, raw := range []string{"null", `{"unexpected":1}`, `{"ipv4Pool":"10.0.0.0/32"}`, `{"ipv6Pool":"127.0.0.1/8"}`} {
		if _, err := (Factory{}).NewServer().Start(context.Background(), json.RawMessage(raw)); err == nil {
			t.Fatal("invalid server config accepted")
		}
	}
	cfg, _ := json.Marshal(ServerConfig{Listen: "127.0.0.1:0", MaxClients: 1})
	session, err := (Factory{}).NewServer().Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	s := session.(*serverSession)
	_ = s.RevokeClient("missing")
	_, _ = s.NewClientConfig(context.Background(), "alice")
	if _, err := s.NewClientConfig(context.Background(), "bob"); err == nil {
		t.Fatal("client limit ignored")
	}
}
func BenchmarkRecordRoundTrip(b *testing.B) {
	for _, count := range []int{1, 8} {
		b.Run(map[int]string{1: "single", 8: "woven"}[count], func(b *testing.B) {
			c, err := newCodec(testDirection())
			if err != nil {
				b.Fatal(err)
			}
			r := record{kind: dataRecord}
			for n := range count {
				r.fragments = append(r.fragments, fragment{id: uint64(n + 1), total: 1024, data: bytes.Repeat([]byte{byte(n)}, 1024/count)})
			}
			b.ReportAllocs()
			b.SetBytes(1024)
			for range b.N {
				packet, err := c.seal(r)
				if err != nil {
					b.Fatal(err)
				}
				if _, err = c.unseal(packet); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(MaxDatagram-1024)/1024*100, "wire-overhead-%")
		})
	}
}

func BenchmarkUDPIsolatedPacketRoundTrip(b *testing.B) {
	f := Factory{}
	s := startServer(b, f)
	raw, g := grantFor(b, s, "benchmark")
	c := connectClient(b, f, raw)
	packet := ipPacket(4, MTU, g.IPv4, "8.8.8.8")
	reply := ipPacket(4, MTU, "8.8.8.8", g.IPv4)
	b.ReportAllocs()
	b.SetBytes(2 * MTU)
	b.ResetTimer()
	for range b.N {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if err := c.WritePacket(ctx, packet); err != nil {
			b.Fatal(err)
		}
		if _, err := s.ReadPacket(ctx); err != nil {
			b.Fatal(err)
		}
		if err := s.WritePacket(ctx, "benchmark", reply); err != nil {
			b.Fatal(err)
		}
		if _, err := c.ReadPacket(ctx); err != nil {
			b.Fatal(err)
		}
		cancel()
	}
}

func TestNoForwardingBeforeAddressConfirmation(t *testing.T) {
	s := startServer(t, Factory{})
	_, g := grantFor(t, s, "alice")
	socket, err := net.Dial("udp", g.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	tx, err := newCodec(g.C2S)
	if err != nil {
		t.Fatal(err)
	}
	data := ipPacket(4, 40, g.IPv4, "8.8.8.8")
	packet, err := tx.seal(record{kind: dataRecord, fragments: []fragment{{id: 1, total: 40, data: data}}})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = socket.Write(packet)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := s.ReadPacket(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("unconfirmed peer forwarded traffic", err)
	}
}
func TestInvalidPacketDoesNotRefreshLiveness(t *testing.T) {
	s := startServer(t, Factory{})
	raw, g := grantFor(t, s, "alice")
	c := connectClient(t, Factory{}, raw)
	tag, _ := decodeSecret(g.C2S.RoutingTag, 16)
	s.mu.Lock()
	serverPeer := s.routes[[16]byte(tag)]
	s.mu.Unlock()
	waitUntil(t, serverPeer.isReady)
	serverPeer.mu.Lock()
	lastSeen := serverPeer.lastSeen
	serverPeer.mu.Unlock()
	c.mu.Lock()
	clientPeer := c.current
	c.mu.Unlock()
	badPacket := ipPacket(4, 40, "10.89.0.99", "8.8.8.8")
	packet, _ := clientPeer.tx.seal(record{kind: dataRecord, fragments: []fragment{{id: 1, total: 40, data: badPacket}}})
	_, _ = c.conn.Write(packet)
	time.Sleep(20 * time.Millisecond)
	serverPeer.mu.Lock()
	unchanged := serverPeer.lastSeen.Equal(lastSeen)
	serverPeer.mu.Unlock()
	if !unchanged {
		t.Fatal("invalid lease refreshed liveness")
	}
}

func TestPendingDeadlineActiveExpiryAndRestartSecrets(t *testing.T) {
	f := Factory{}
	s := startServer(t, f)
	raw, g := grantFor(t, s, "alice")
	tag, _ := decodeSecret(g.C2S.RoutingTag, 16)
	s.mu.Lock()
	pending := s.routes[[16]byte(tag)]
	s.mu.Unlock()
	pending.maintain(g.ActivateBy)
	select {
	case <-pending.done:
	default:
		t.Fatal("pending grant did not expire")
	}
	fresh, freshGrant := grantFor(t, s, "alice")
	c := connectClient(t, f, fresh)
	c.mu.Lock()
	active := c.current
	c.mu.Unlock()
	active.maintain(freshGrant.ExpiresAt)
	waitUntil(t, func() bool {
		select {
		case <-c.Done():
			return true
		default:
			return false
		}
	})
	if !errors.Is(c.Err(), ErrExpired) {
		t.Fatal("hard expiry not enforced", c.Err())
	}
	restarted := startServer(t, f)
	_, after := grantFor(t, restarted, "alice")
	if after.C2S.Key == g.C2S.Key || after.S2C.Key == g.S2C.Key || bytes.Equal(fresh, raw) {
		t.Fatal("restart or new grant reused secrets")
	}
}

func TestIPv6OuterUDPRoundTrip(t *testing.T) {
	cfg, _ := json.Marshal(ServerConfig{Listen: "[::1]:0"})
	session, err := (Factory{}).NewServer().Start(context.Background(), cfg)
	if err != nil {
		t.Skip("IPv6 loopback unavailable:", err)
	}
	defer session.Close()
	s := session.(*serverSession)
	raw, g := grantFor(t, s, "ipv6")
	c := connectClient(t, Factory{}, raw)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	packet := ipPacket(6, MTU, g.IPv6, "2001:4860:4860::8888")
	if err := c.WritePacket(ctx, packet); err != nil {
		t.Fatal(err)
	}
	got, err := s.ReadPacket(ctx)
	if err != nil || !bytes.Equal(got.Data, packet) {
		t.Fatal("IPv6 UDP transport failed", err)
	}
}

//go:build linux

package netroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

const serverDevice = "mn-server"
const serverTable = "morphnet_server"

var interfacePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)

// Server bridges decrypted packets to a single nonpersistent TUN. The lease
// index is updated under the same lock as provisioning/revocation and delivery.
// Return traffic can only be sent to a currently provisioned, ready owner.
type Server struct {
	morphweft.PacketServer
	tun    *os.File
	tx     *transaction
	lock   *os.File
	mu     sync.Mutex
	leases map[netip.Addr]string
	owners map[string][]netip.Addr
	once   sync.Once
	cancel context.CancelFunc
	wg     sync.WaitGroup
	err    error
}

func configureServer(r runner, t *transaction, egress string) (*os.File, error) {
	if !interfacePattern.MatchString(egress) || strings.HasPrefix(egress, "mn-") {
		return nil, errors.New("invalid server egress interface")
	}
	if _, e := net.InterfaceByName(egress); e != nil {
		return nil, errors.New("server egress interface does not exist")
	}
	b, e := os.ReadFile("/proc/sys/net/ipv4/ip_forward")
	if e != nil || strings.TrimSpace(string(b)) != "1" {
		return nil, errors.New("server routing requires administrator-enabled net.ipv4.ip_forward=1")
	}
	if e := ensureFree(r, serverDevice, serverTable); e != nil {
		return nil, e
	}
	// Refuse to shadow an administrator's existing routes for the lease pool.
	routes, err := r.Run(cmd("ip", "-4", "-j", "route", "show", "table", "all"))
	if err != nil {
		return nil, ErrSetup
	}
	var rows []struct {
		Dst string `json:"dst"`
	}
	if json.Unmarshal(routes, &rows) != nil {
		return nil, ErrSetup
	}
	pool := netip.MustParsePrefix(Pool4)
	for _, row := range rows {
		prefix, err := netip.ParsePrefix(row.Dst)
		if err != nil {
			if a, e := netip.ParseAddr(row.Dst); e == nil {
				prefix = netip.PrefixFrom(a, 32)
			} else {
				continue
			}
		}
		if prefix.Bits() > 0 && prefix.Overlaps(pool) {
			return nil, errors.New("server lease pool overlaps an existing route")
		}
	}

	f, e := openTUN(serverDevice)
	if e != nil {
		return nil, e
	}
	fail := func() (*os.File, error) { t.Close(); f.Close(); return nil, ErrSetup }
	for _, c := range []command{
		cmd("ip", "link", "set", "dev", serverDevice, "mtu", "1280"),
		cmd("ip", "addr", "add", "10.89.0.1/24", "dev", serverDevice),
		cmd("ip", "link", "set", "dev", serverDevice, "up"),
	} {
		if _, e = r.Run(c); e != nil {
			return fail()
		}
	}
	// Established firewall chains may still reject these packets. An accept in
	// our chain does not override another administrator's drop policy.
	rules := fmt.Sprintf(`create table inet %s
table inet %s {
 chain input { type filter hook input priority -10; policy accept; iifname %q counter drop; }
 chain forward { type filter hook forward priority -10; policy accept;
 iifname %q oifname %q ip saddr %s ip daddr != %s ct mark set 0x4d4e0001 accept;
 iifname %q counter drop;
 oifname %q iifname %q ip daddr %s ct state established,related accept;
 oifname %q counter drop;
 }
 chain nat { type nat hook postrouting priority srcnat; policy accept; iifname %q oifname %q ip saddr %s masquerade; }
}
`, serverTable, serverTable, serverDevice, serverDevice, egress, Pool4, Pool4, serverDevice, serverDevice, egress, Pool4, serverDevice, serverDevice, egress, Pool4)
	if e = t.apply(command{Tool: "nft", Args: []string{"-f", "-"}, Input: rules}, cmd("nft", "delete", "table", "inet", serverTable)); e != nil {
		return fail()
	}
	return f, nil
}
func StartServer(ctx context.Context, p morphweft.PacketServer, egress string) (*Server, error) {
	if os.Geteuid() != 0 {
		return nil, errors.New("server --routing requires root (desktop must remain unprivileged)")
	}
	lock, e := lockRuntime("/run/morphnet-server", "server")
	if e != nil {
		return nil, e
	}
	r := systemRunner{}
	path := filepath.Join("/run/morphnet-server", "server.json")
	if e = recoverTransaction(r, path); e != nil {
		lock.Close()
		return nil, e
	}
	t := &transaction{r: r, path: path}
	tun, e := configureServer(r, t, egress)
	if e != nil {
		lock.Close()
		return nil, e
	}
	if e = clearConntrack(netip.Addr{}); e != nil {
		t.Close()
		tun.Close()
		lock.Close()
		return nil, e
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &Server{PacketServer: p, tun: tun, tx: t, lock: lock, leases: map[netip.Addr]string{}, owners: map[string][]netip.Addr{}, cancel: cancel}
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		defer func() { go s.Close() }()
		buf := make([]byte, MTU+1)
		for {
			n, e := tun.Read(buf)
			if e != nil {
				return
			}
			dst, ok := destination(buf[:n])
			if !ok {
				continue
			}
			s.mu.Lock()
			id := s.leases[dst]
			if id != "" {
				e = p.WritePacket(lifetime, id, buf[:n])
			}
			s.mu.Unlock()
			if e != nil && !errors.Is(e, morphweft.ErrQueueFull) && !errors.Is(e, morphweft.ErrNotReady) && !errors.Is(e, morphweft.ErrPacket) {
				return
			}
		}
	}()
	go func() {
		defer s.wg.Done()
		defer func() { go s.Close() }()
		for {
			packet, e := p.ReadPacket(lifetime)
			if e != nil {
				return
			}
			s.mu.Lock()
			a, ok := source(packet.Data)
			if ok && s.leases[a] == packet.ClientID {
				_, e = tun.Write(packet.Data)
			}
			s.mu.Unlock()
			if e != nil {
				return
			}
		}
	}()
	go func() {
		select {
		case <-lifetime.Done():
			s.Close()
		case <-p.Done():
			s.Close()
		}
	}()
	return s, nil
}
func source(p []byte) (netip.Addr, bool) {
	if len(p) >= 20 && p[0]>>4 == 4 {
		return netip.AddrFrom4([4]byte(p[12:16])), true
	}
	return netip.Addr{}, false
}
func destination(p []byte) (netip.Addr, bool) {
	if len(p) >= 20 && p[0]>>4 == 4 {
		return netip.AddrFrom4([4]byte(p[16:20])), true
	}
	return netip.Addr{}, false
}
func (s *Server) NewClientConfig(ctx context.Context, id string) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, e := s.PacketServer.NewClientConfig(ctx, id)
	if e != nil {
		return nil, e
	}
	var g morphweft.Grant
	if json.Unmarshal(b, &g) != nil {
		return nil, ErrSetup
	}
	a, e := netip.ParseAddr(g.IPv4)
	if e != nil || !netip.MustParsePrefix(Pool4).Contains(a) {
		return nil, ErrSetup
	}
	if owner := s.leases[a]; owner != "" && owner != id {
		return nil, ErrSetup
	}
	if len(s.owners[id]) == 0 {
		if e = clearConntrack(a); e != nil {
			_ = s.PacketServer.RevokeClient(id)
			return nil, e
		}
	}
	s.leases[a] = id
	s.owners[id] = []netip.Addr{a}
	return b, nil
}
func (s *Server) RevokeClient(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	addresses := s.owners[id]
	for _, a := range addresses {
		if s.leases[a] == id {
			delete(s.leases, a)
		}
	}
	delete(s.owners, id)
	result := s.PacketServer.RevokeClient(id)
	for _, a := range addresses {
		result = errors.Join(result, clearConntrack(a))
	}
	return result
}
func (s *Server) NeedsRenewal(id string) bool {
	if p, ok := s.PacketServer.(protocol.RenewalProvider); ok {
		return p.NeedsRenewal(id)
	}
	return false
}
func (s *Server) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.PacketServer.Close()
		s.tun.Close()
		s.wg.Wait()
		s.err = s.tx.Close()
		if e := clearConntrack(netip.Addr{}); e != nil {
			s.err = errors.Join(s.err, e)
		}
		s.lock.Close()
	})
	return s.err
}

// CleanupServer is used by systemd ExecStopPost after an uncatchable crash.
func CleanupServer() error {
	if os.Geteuid() != 0 {
		return ErrSetup
	}
	lock, e := lockRuntime("/run/morphnet-server", "server")
	if e != nil {
		return e
	}
	defer lock.Close()
	return errors.Join(recoverTransaction(systemRunner{}, "/run/morphnet-server/server.json"), clearConntrack(netip.Addr{}))
}

func (s *Server) PeerStats(id string) protocol.PeerStats {
	if p, ok := s.PacketServer.(protocol.PeerReporter); ok {
		return p.PeerStats(id)
	}
	return protocol.PeerStats{}
}

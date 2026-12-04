//go:build linux

package netroute

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
	"github.com/vishvananda/netlink"
)

// dnsFixture models only resolved's per-link state. IP/TUN/routes/nftables,
// HTTPS/UDP encryption, DNS payloads, and TCP responses use real kernel paths.
// A rootless namespace cannot start resolved under its unmapped service UID.
type dnsFixture struct {
	systemRunner
	mu            sync.Mutex
	calls         []command
	failAt, count int
}

func (r *dnsFixture) Run(c command) ([]byte, error) {
	r.mu.Lock()
	r.count++
	n := r.count
	r.calls = append(r.calls, c)
	r.mu.Unlock()
	if n == r.failAt {
		return nil, errors.New("injected configuration failure")
	}
	if c.Tool == "resolvectl" {
		return nil, nil
	}
	return r.systemRunner.Run(c)
}
func TestNamespace(t *testing.T) {
	role := os.Getenv("MORPHNET_NS_ROLE")
	if role == "" {
		t.Skip("run scripts/test-linux-routing.sh (isolated namespaces only)")
	}
	if os.Geteuid() != 0 {
		t.Fatal("namespace setup must map current user to namespace root")
	}
	switch role {
	case "internet":
		namespaceInternet(t)
	case "server":
		namespaceServer(t)
	case "client":
		namespaceClient(t)
	case "crash":
		var req Request
		if json.Unmarshal([]byte(os.Getenv("MORPHNET_NS_REQUEST")), &req) != nil {
			t.Fatal("bad crash fixture request")
		}
		r := &dnsFixture{}
		tx := &transaction{r: r, path: os.Getenv("MORPHNET_NS_JOURNAL")}
		tun, _, e := configureClient(r, tx, req)
		if e != nil {
			t.Fatal(e)
		}
		defer tun.Close()
		if e = os.WriteFile(os.Getenv("MORPHNET_NS_READY"), []byte("ready"), 0600); e != nil {
			t.Fatal(e)
		}
		select {}
	case "server-cleanup":
		flows, e := netlink.ConntrackTableList(netlink.ConntrackTable, netlink.InetFamily(2))
		if e != nil {
			t.Fatal(e)
		}
		unrelated := 0
		for _, flow := range flows {
			if flow.Mark == 0 {
				unrelated++
			}
		}
		if unrelated == 0 {
			t.Fatal("missing unrelated conntrack fixture")
		}
		if e := CleanupServer(); e != nil {
			t.Fatal(e)
		}
		if e := CleanupServer(); e != nil {
			t.Fatal(e)
		}
		flows, e = netlink.ConntrackTableList(netlink.ConntrackTable, netlink.InetFamily(2))
		if e != nil {
			t.Fatal(e)
		}
		remaining := 0
		for _, flow := range flows {
			if (ownedFlows{}).MatchConntrackFlow(flow) {
				t.Fatal("owned NAT state survived crash recovery")
			}
			if flow.Mark == 0 {
				remaining++
			}
		}
		if remaining < unrelated {
			t.Fatal("cleanup removed unrelated conntrack state")
		}
		if _, e := (systemRunner{}).Run(cmd("nft", "list", "table", "inet", "unrelated")); e != nil {
			t.Fatal("server removed unrelated firewall", e)
		}
		if _, e := (systemRunner{}).Run(cmd("ip", "link", "show", "dev", serverDevice)); e == nil {
			t.Fatal("server crash left TUN")
		}
		if _, e := (systemRunner{}).Run(cmd("nft", "list", "table", "inet", serverTable)); e == nil {
			t.Fatal("server crash left firewall")
		}
	default:
		t.Fatal("unknown namespace role")
	}
}
func namespaceInternet(t *testing.T) {
	c, e := net.ListenPacket("udp4", "1.1.1.1:53")
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	go func() {
		b := make([]byte, 1500)
		for {
			n, a, e := c.ReadFrom(b)
			if e != nil {
				return
			}
			if n < 12 {
				continue
			}
			reply := append([]byte(nil), b[:n]...)
			reply[2] = 0x81
			reply[3] = 0x80
			reply[7] = 1
			reply = append(reply, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 198, 51, 100, 2)
			c.WriteTo(reply, a)
		}
	}()
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s", r.RemoteAddr, r.URL.Path)
		if strings.Contains(r.URL.Path, "blob") {
			_, _ = w.Write(bytes.Repeat([]byte(r.URL.Path), 4096))
		}
	})
	if e = http.ListenAndServe("198.51.100.2:8080", nil); e != nil {
		t.Fatal(e)
	}
}
func namespaceServer(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reg := &protocol.Registry{}
	f := morphweft.Factory{}
	reg.Register(f)
	endpoint := "192.0.2.1:8443"
	if os.Getenv("MORPHNET_NS_IPV6") == "1" {
		endpoint = "[2001:db8:1::1]:8443"
	}
	b, _ := json.Marshal(morphweft.ServerConfig{Listen: endpoint, Advertise: endpoint})
	p, e := f.NewServer().Start(ctx, b)
	if e != nil {
		t.Fatal(e)
	}
	defer p.Close()
	adapter, e := StartServer(ctx, p.(morphweft.PacketServer), "se")
	if e != nil {
		t.Fatal(e)
	}
	defer adapter.Close()
	identity, e := control.LoadIdentity(filepath.Join(os.Getenv("MORPHNET_NS_DIR"), "identity"))
	if e != nil {
		t.Fatal(e)
	}
	server := control.NewServer(identity, reg)
	server.SetRoutingAvailable(true)
	server.AttachProtocol(morphweft.ID, adapter)
	listener, e := net.Listen("tcp", "0.0.0.0:8443")
	if e != nil {
		t.Fatal(e)
	}
	profile, _ := identity.Profile("192.0.2.1:8443")
	inv, _ := connection.Encode(profile)
	if e = os.WriteFile(filepath.Join(os.Getenv("MORPHNET_NS_DIR"), "invitation"), []byte(inv), 0600); e != nil {
		t.Fatal(e)
	}
	t.Fatal(server.Serve(ctx, listener))
}
func namespaceClient(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	r := systemRunner{}
	for _, c := range []command{
		command{Tool: "nft", Args: []string{"-f", "-"}, Input: "table inet unrelated { chain keep { type filter hook output priority 0; policy accept; }\n}\n"},
		cmd("ip", "route", "add", "203.0.113.99/32", "dev", "c"),
	} {
		if b, e := r.Run(c); e != nil {
			t.Fatalf("fixture: %s %v", b, e)
		}
	}
	mainBefore, e := mainRoutes(r)
	if e != nil {
		t.Fatal(e)
	}
	firewallBefore, e := r.Run(cmd("nft", "list", "table", "inet", "unrelated"))
	if e != nil {
		t.Fatal(e)
	}
	value, e := os.ReadFile(filepath.Join(os.Getenv("MORPHNET_NS_DIR"), "invitation"))
	if e != nil {
		t.Fatal(e)
	}
	profile, e := connection.Parse(string(value))
	if e != nil {
		t.Fatal(e)
	}
	controlClient, e := control.NewClient(profile)
	if e != nil {
		t.Fatal(e)
	}
	defer controlClient.Close()
	owner, e := controlClient.Connect(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer controlClient.Disconnect(context.Background(), owner.ID)
	var renewals atomic.Int32
	renew := func(ctx context.Context) (json.RawMessage, error) {
		renewals.Add(1)
		return controlClient.NewTunnelConfig(ctx, owner.ID, morphweft.ID)
	}
	b, e := renew(ctx)
	if e != nil {
		t.Fatal(e)
	}
	var g morphweft.Grant
	if json.Unmarshal(b, &g) != nil {
		t.Fatal("bad grant")
	}
	req := Request{IPv4: g.IPv4, IPv6: g.IPv6, Endpoints: []string{"192.0.2.1"}}
	udpIP, _, _ := net.SplitHostPort(g.Endpoint)
	if udpIP != "192.0.2.1" {
		req.Endpoints = append(req.Endpoints, udpIP)
	}
	// Every mutation stage is fault-injected against real kernel resources.
	// Each rollback must leave unrelated routes/firewall intact and allow retry.
	if os.Getenv("MORPHNET_NS_CLIENT") == "1" {
		probe := &dnsFixture{}
		tx := &transaction{r: probe, path: filepath.Join(t.TempDir(), "probe")}
		tun, _, e := configureClient(probe, tx, req)
		if e != nil {
			t.Fatal("probe", e)
		}
		stages := probe.count
		tx.Close()
		tun.Close()
		for n := 7; n <= stages; n++ { // The first six commands are read-only preflight.
			dr := &dnsFixture{failAt: n}
			tx := &transaction{r: dr, path: filepath.Join(t.TempDir(), "failure")}
			tun, _, e := configureClient(dr, tx, req)
			if e == nil {
				tx.Close()
				tun.Close()
			}
			if _, e := r.Run(cmd("ip", "link", "show", "dev", clientDevice)); e == nil {
				t.Fatalf("TUN leaked at failure %d", n)
			}
			if e = recoverTransaction(r, tx.path); e != nil {
				t.Fatalf("recovery %d: %v", n, e)
			}
		}
	}
	if os.Getenv("MORPHNET_NS_CLIENT") == "1" {
		// SIGKILL must destroy the nonpersistent link. Recover the remaining
		// owned rules/table from the write-ahead journal, then recover again.
		dir := t.TempDir()
		journal := filepath.Join(dir, "crash.json")
		ready := filepath.Join(dir, "ready")
		request, _ := json.Marshal(req)
		executable, e := os.Executable()
		if e != nil {
			t.Fatal(e)
		}
		child := exec.Command(executable, "-test.run", "^TestNamespace$")
		child.Env = append(os.Environ(), "MORPHNET_NS_ROLE=crash", "MORPHNET_NS_REQUEST="+string(request), "MORPHNET_NS_JOURNAL="+journal, "MORPHNET_NS_READY="+ready)
		if e = child.Start(); e != nil {
			t.Fatal(e)
		}
		defer child.Process.Kill()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, e = os.Stat(ready); e == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, e = os.Stat(ready); e != nil {
			t.Fatal("crash fixture failed to activate", e)
		}
		child.Process.Kill()
		child.Wait()
		if _, e = r.Run(cmd("ip", "link", "show", "dev", clientDevice)); e == nil {
			t.Fatal("SIGKILL left persistent TUN")
		}
		dr := &dnsFixture{}
		if e = recoverTransaction(dr, journal); e != nil {
			t.Fatal("crash recovery", e)
		}
		if e = recoverTransaction(dr, journal); e != nil {
			t.Fatal("repeated crash recovery", e)
		}
		if e = ensureFree(r, clientDevice, clientTable, "10000"); e != nil {
			t.Fatal(e)
		}
	}

	// Existing reserved resources cause a clean refusal, never overwrite.
	conflict := command{Tool: "nft", Args: []string{"-f", "-"}, Input: "table inet morphnet_client { chain sentinel { }\n}\n"}
	if b, e := r.Run(conflict); e != nil {
		t.Fatalf("conflict fixture: %s %v", b, e)
	}
	tx := &transaction{r: &dnsFixture{}}
	if tun, _, e := configureClient(tx.r, tx, req); e == nil {
		tun.Close()
		t.Fatal("overwrote reserved firewall")
	}
	if b, e := r.Run(cmd("nft", "list", "table", "inet", clientTable)); e != nil || !strings.Contains(string(b), "sentinel") {
		t.Fatal("conflicting firewall not preserved", e)
	}
	r.Run(cmd("nft", "delete", "table", "inet", clientTable))
	if b, e := r.Run(cmd("ip", "rule", "add", "priority", "10000", "lookup", "main")); e != nil {
		t.Fatal(string(b), e)
	}
	if tun, _, e := configureClient(tx.r, tx, req); e == nil {
		tun.Close()
		t.Fatal("overwrote reserved priority")
	}
	r.Run(cmd("ip", "rule", "del", "priority", "10000", "lookup", "main"))

	driver := morphweft.Factory{}.NewClient()
	driver.(protocol.ConfigRenewingClient).SetConfigRenewer(renew)
	session, e := driver.Connect(ctx, b)
	if e != nil {
		t.Fatal(e)
	}
	defer session.Close()
	packet := session.(morphweft.PacketSession)
	if e = os.MkdirAll(filepath.Dir(SocketPath), 0700); e != nil {
		t.Fatal(e)
	}
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: SocketPath, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	helperContext, stopHelper := context.WithCancel(ctx)
	defer stopHelper()
	dr := &dnsFixture{}
	helperDone := make(chan struct{})
	go func() {
		defer close(helperDone)
		c, e := listener.AcceptUnix()
		if e == nil {
			serveHelper(helperContext, c, dr, filepath.Join(t.TempDir(), "client.json"))
		}
	}()
	device, e := Activate(ctx, req, packet)
	if e != nil {
		t.Fatal(e)
	}
	defer device.Close()
	checkHTTP := func(marker string) {
		t.Helper()
		tr := &http.Transport{Proxy: nil, DisableKeepAlives: true}
		defer tr.CloseIdleConnections()
		client := &http.Client{Transport: tr, Timeout: 3 * time.Second}
		resp, e := client.Get("http://198.51.100.2:8080/" + marker)
		if e != nil {
			t.Fatal("internet TCP", e)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.Contains(marker, "blob") && len(body) < 32000 {
			t.Fatal("large bidirectional TCP transfer truncated")
		}
		if !strings.HasPrefix(string(body), "198.51.100.1:") || !strings.HasSuffix(string(body), "/"+marker) {
			t.Fatalf("wrong return delivery/NAT: %s", body)
		}
	}
	checkHTTP("blob-" + g.IPv4)
	for n := 0; n < 6; n++ {
		checkHTTP(fmt.Sprintf("%s-%d", g.IPv4, n))
	}
	for _, ip := range req.Endpoints {
		if b, e := r.Run(cmd("ip", "-j", "route", "get", ip)); e != nil || !strings.Contains(string(b), `"dev":"c"`) {
			t.Fatalf("endpoint recursively tunneled: %s %v", b, e)
		}
	}
	if _, e := r.Run(cmd("ip", "-6", "route", "get", "2606:4700:4700::1111")); e == nil {
		t.Fatal("IPv6 escaped unreachable policy")
	}
	// Real DNS request/response through the TUN, encrypted UDP, server stack and NAT.
	dns, e := net.DialTimeout("udp4", "1.1.1.1:53", time.Second)
	if e != nil {
		t.Fatal(e)
	}
	dns.SetDeadline(time.Now().Add(3 * time.Second))
	query := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 4, 't', 'e', 's', 't', 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e', 0, 0, 1, 0, 1}
	dns.Write(query)
	answer := make([]byte, 512)
	n, e := dns.Read(answer)
	dns.Close()
	if e != nil || n < 12 || binary.BigEndian.Uint16(answer[6:8]) != 1 {
		t.Fatal("tunneled DNS failed", e)
	}
	// Rotation uses the same packet session and helper: no new TUN/routes/DNS.
	before, _ := r.Run(cmd("ip", "-j", "link", "show", "dev", clientDevice))
	session.(protocol.RenewalRequester).RequestRenewal()
	time.Sleep(1300 * time.Millisecond)
	checkHTTP("after-renewal")
	if renewals.Load() < 2 {
		t.Fatal("renewal callback did not run")
	}
	after, _ := r.Run(cmd("ip", "-j", "link", "show", "dev", clientDevice))
	if string(before) != string(after) {
		t.Fatal("renewal changed link")
	}
	if session.Stats().UploadedBytes == 0 || session.Stats().DownloadedBytes == 0 {
		t.Fatal("payload counters are zero")
	}
	// Revocation prevents further delivery while another owner remains unaffected.
	if e = controlClient.Disconnect(ctx, owner.ID); e != nil {
		t.Fatal(e)
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 300 * time.Millisecond}
	if resp, e := client.Get("http://198.51.100.2:8080/revoked"); e == nil {
		resp.Body.Close()
		t.Fatal("revoked owner delivered traffic")
	}
	device.Close()
	select {
	case <-helperDone:
	case <-time.After(5 * time.Second):
		t.Fatal("helper failed to clean up")
	}
	mainAfter, e := mainRoutes(r)
	if e != nil || mainAfter != mainBefore {
		t.Fatal("unrelated main routes changed", e)
	}
	firewallAfter, e := r.Run(cmd("nft", "list", "table", "inet", "unrelated"))
	if e != nil || string(firewallBefore) != string(firewallAfter) {
		t.Fatal("unrelated firewall changed", e)
	}
	if _, e = r.Run(cmd("nft", "list", "table", "inet", clientTable)); e == nil {
		t.Fatal("owned firewall remains")
	}
	if e = ensureFree(r, clientDevice, clientTable, "10000"); e != nil {
		t.Fatal("routing resources leaked", e)
	}
	// The setup channel must also close and clean up on helper shutdown and
	// uplink changes, while the independent raw transport remains connected.
	for _, mode := range []string{"helper-stop", "uplink-change", "transport-loss"} {
		owner, e = controlClient.Connect(ctx)
		if e != nil {
			t.Fatal(e)
		}
		cfg, e := controlClient.NewTunnelConfig(ctx, owner.ID, morphweft.ID)
		if e != nil {
			t.Fatal(e)
		}
		if json.Unmarshal(cfg, &g) != nil {
			t.Fatal("bad lifecycle grant")
		}
		req.IPv4, req.IPv6 = g.IPv4, g.IPv6
		p, e := morphweft.Factory{}.NewClient().Connect(ctx, cfg)
		if e != nil {
			t.Fatal(e)
		}
		helperCtx, stop := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			c, e := listener.AcceptUnix()
			if e == nil {
				serveHelper(helperCtx, c, &dnsFixture{}, filepath.Join(t.TempDir(), "lifecycle.json"))
			}
		}()
		d, e := Activate(ctx, req, p.(morphweft.PacketSession))
		if e != nil {
			stop()
			p.Close()
			t.Fatal(mode, e)
		}
		switch mode {
		case "helper-stop":
			stop()
		case "transport-loss":
			p.Close()
		case "uplink-change":
			if b, e := r.Run(cmd("ip", "route", "add", "203.0.113.100/32", "dev", "c")); e != nil {
				t.Fatal(string(b), e)
			}
		}
		select {
		case <-d.Done():
		case <-time.After(4 * time.Second):
			t.Fatal(mode, "did not stop device routing")
		}
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal(mode, "cleanup stalled")
		}
		d.Close()
		stop()
		p.Close()
		controlClient.Disconnect(ctx, owner.ID)
		if mode == "uplink-change" {
			if b, e := r.Run(cmd("ip", "route", "del", "203.0.113.100/32", "dev", "c")); e != nil {
				t.Fatal(string(b), e)
			}
		}
		if e = ensureFree(r, clientDevice, clientTable, "10000"); e != nil {
			t.Fatal(mode, "leaked resources", e)
		}
	}

	dr.mu.Lock()
	defer dr.mu.Unlock()
	var dnsSet, dnsReverted bool
	for _, c := range dr.calls {
		if c.Tool == "resolvectl" && c.Args[0] == "dns" {
			dnsSet = true
		}
		if c.Tool == "resolvectl" && c.Args[0] == "revert" {
			dnsReverted = true
		}
	}
	if !dnsSet || !dnsReverted {
		t.Fatal("per-link DNS lifecycle missing")
	}
}

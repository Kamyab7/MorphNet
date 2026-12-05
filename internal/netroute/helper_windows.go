package netroute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"
	"unsafe"

	"github.com/Kamyab7/MorphNet/internal/netroute/winfirewall"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// windowsSetup is a step boundary for cancellation, rollback, and fault injection.
type windowsSetup interface {
	Prepare() error
	Adapter() error
	Endpoints() error
	Address() error
	DNS() error
	Firewall() error
	Routes() error
	Close() error
}

func configureWindows(ctx context.Context, ops windowsSetup) error {
	for _, step := range []func() error{ops.Prepare, ops.Adapter, ops.Endpoints, ops.Address, ops.Firewall, ops.DNS, ops.Routes} {
		if err := ctx.Err(); err != nil {
			return errors.Join(err, ops.Close())
		}
		if err := step(); err != nil {
			return errors.Join(err, ops.Close())
		}
	}
	if err := ctx.Err(); err != nil {
		return errors.Join(err, ops.Close())
	}
	return nil
}

type windowsNetwork struct {
	req      Request
	path     string
	journal  windowsJournal
	adapter  *wintun.Adapter
	session  *wintun.Session
	luid     winipcfg.LUID
	firewall bool
}

func (n *windowsNetwork) Prepare() error {
	var err error
	n.journal = windowsJournal{Version: 1}
	n.journal.Routes, err = endpointRoutes(n.req)
	if err != nil {
		return err
	}
	return saveWindowsJournal(n.path, n.journal)
}
func (n *windowsNetwork) Adapter() error {
	a, err := wintun.CreateAdapter(windowsAdapterName, "Wintun", &adapterGUID)
	if err != nil {
		return err
	}
	n.adapter = a
	n.luid = winipcfg.LUID(a.LUID())
	s, err := a.StartSession(0x400000)
	if err != nil {
		return err
	}
	n.session = &s
	return nil
}
func (n *windowsNetwork) Endpoints() error {
	for _, r := range n.journal.Routes {
		luid, err := r.luid()
		if err != nil {
			return err
		}
		if err = luid.AddRoute(r.Destination, r.NextHop, r.Metric); err != nil {
			return err
		}
	}
	return nil
}
func (n *windowsNetwork) Address() error {
	if err := n.luid.AddIPAddress(netip.PrefixFrom(netip.MustParseAddr(n.req.IPv4), 32)); err != nil {
		return err
	}
	for _, family := range []winipcfg.AddressFamily{windows.AF_INET, windows.AF_INET6} {
		iface, err := n.luid.IPInterface(family)
		if err != nil {
			return err
		}
		iface.NLMTU = MTU
		iface.UseAutomaticMetric = false
		iface.Metric = 0
		iface.DadTransmits = 0
		iface.RouterDiscoveryBehavior = winipcfg.RouterDiscoveryDisabled
		if err = iface.Set(); err != nil {
			return err
		}
	}
	return nil
}

var windowsDNS = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("9.9.9.9")}

func (n *windowsNetwork) DNS() error { return n.luid.SetDNS(windows.AF_INET, windowsDNS, nil) }
func (n *windowsNetwork) Firewall() error {
	var endpoints []netip.Addr
	for _, ip := range n.req.Endpoints {
		endpoints = append(endpoints, netip.MustParseAddr(ip))
	}
	if err := winfirewall.EnableFirewall(uint64(n.luid), endpoints, windowsDNS); err != nil {
		return err
	}
	n.firewall = true
	return nil
}
func (n *windowsNetwork) Routes() error {
	// More specific than default routes without modifying the user's defaults.
	for _, prefix := range []string{"0.0.0.0/1", "128.0.0.0/1"} {
		if err := n.luid.AddRoute(netip.MustParsePrefix(prefix), netip.IPv4Unspecified(), 0); err != nil {
			return err
		}
	}
	return nil
}
func (n *windowsNetwork) Close() error {
	if n.session != nil {
		n.session.End()
		n.session = nil
	}
	var result error
	if n.adapter != nil {
		result = errors.Join(result, n.luid.FlushDNS(windows.AF_INET), n.luid.FlushDNS(windows.AF_INET6), n.luid.FlushRoutes(windows.AF_UNSPEC))
		// WintunCloseAdapter has a void ABI; the Go wrapper's returned last-error
		// value is not meaningful. Closing the creator removes this adapter.
		_ = n.adapter.Close()
		n.adapter = nil
	}
	result = errors.Join(result, recoverWindows(n.path))
	if n.firewall {
		winfirewall.DisableFirewall()
		n.firewall = false
	}
	return result
}

func helperMutex() (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)")
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	h, err := windows.CreateMutex(&sa, true, windows.StringToUTF16Ptr(`Global\MorphNet.Helper`))
	if err != nil {
		if h != 0 {
			windows.CloseHandle(h)
		}
		return 0, err
	}
	return h, nil
}

// RunWindowsHelper recovers owned resources before accepting a single user.
// cleanupOnly is also used by the installer after the service has stopped.
func RunWindowsHelper(ctx context.Context, sid string, cleanupOnly bool, ready func(), power <-chan struct{}) error {
	lock, err := helperMutex()
	if err != nil {
		return err
	}
	defer windows.CloseHandle(lock)
	path, err := journalPath()
	if err != nil {
		return err
	}
	if err = recoverWindows(path); err != nil {
		return err
	}
	if cleanupOnly {
		return nil
	}
	l, err := listenWindowsHelper(sid)
	if err != nil {
		return err
	}
	defer l.Close()
	var activeMu sync.Mutex
	var active net.Conn
	stopped := make(chan struct{})
	defer close(stopped)
	go func() {
		for {
			select {
			case <-ctx.Done():
				l.Close()
				activeMu.Lock()
				if active != nil {
					active.Close()
				}
				activeMu.Unlock()
				return
			case <-power:
				activeMu.Lock()
				if active != nil {
					active.Close()
				}
				activeMu.Unlock()
			case <-stopped:
				return
			}
		}
	}()
	if ready != nil {
		ready()
	}
	// Serve synchronously: no overlapping ownership of adapter, journal, or WFP.
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		peer, e := pipePeerSID(c, false)
		if e != nil || peer != sid {
			c.Close()
			continue
		}
		activeMu.Lock()
		active = c
		activeMu.Unlock()
		err = serveWindowsHelper(ctx, c, path)
		activeMu.Lock()
		active = nil
		activeMu.Unlock()
		if err != nil {
			return err
		}
	}
}
func serveWindowsHelper(parent context.Context, c net.Conn, path string) (result error) {
	defer c.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	closed := make(chan struct{})
	defer close(closed)
	go func() {
		select {
		case <-ctx.Done():
			c.Close()
		case <-closed:
		}
	}()
	c.SetDeadline(time.Now().Add(25 * time.Second))
	b, err := readFrame(c, 4096)
	if err != nil {
		return nil
	}
	req, err := decodeRequest(b)
	if err != nil {
		return nil
	}
	packets := make(chan []byte, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			p, e := readFrame(c, MTU)
			if e != nil {
				return
			}
			select {
			case packets <- p:
			case <-ctx.Done():
				return
			}
		}
	}()
	// All packet workers must exit before ending the Wintun session.
	defer wg.Wait()
	n := &windowsNetwork{req: req, path: path}
	defer func() {
		if e := n.Close(); e != nil {
			result = e
		}
	}()
	defer func() { cancel(); c.Close(); wg.Wait() }()
	baseline, err := routeSnapshot(0, nil)
	if err != nil {
		return nil
	}
	if err = configureWindows(ctx, n); err != nil {
		_ = writeFrame(c, []byte("setup failed"))
		return fmt.Errorf("Windows routing setup: %w", err)
	}
	if writeFrame(c, []byte("ready")) != nil {
		return nil
	}
	c.SetDeadline(time.Time{})
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		event := n.session.ReadWaitEvent()
		for ctx.Err() == nil {
			p, e := n.session.ReceivePacket()
			if errors.Is(e, windows.ERROR_NO_MORE_ITEMS) {
				if _, e = windows.WaitForSingleObject(event, 100); e != nil {
					return
				}
				continue
			}
			if e != nil {
				return
			}
			// Copy before releasing the driver-owned receive buffer.
			out := append([]byte(nil), p...)
			n.session.ReleaseReceivePacket(p)
			if len(out) <= MTU && len(out) >= 20 && out[0]>>4 == 4 {
				if writeFrame(c, out) != nil {
					return
				}
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case p := <-packets:
				if len(p) < 20 || p[0]>>4 != 4 || netip.AddrFrom4([4]byte(p[16:20])) != netip.MustParseAddr(req.IPv4) {
					continue
				}
				out, e := n.session.AllocateSendPacket(len(p))
				if errors.Is(e, windows.ERROR_BUFFER_OVERFLOW) {
					continue
				}
				if e != nil {
					return
				}
				copy(out, p)
				n.session.SendPacket(out)
			}
		}
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return nil
		case now := <-ticker.C:
			// A long clock gap covers suspend/resume even if the uplink is unchanged.
			if now.Sub(last) > 5*time.Second {
				return nil
			}
			last = now
			snapshot, e := routeSnapshot(n.luid, n.journal.Routes)
			if e != nil || snapshot != baseline {
				return nil
			}
		}
	}
}

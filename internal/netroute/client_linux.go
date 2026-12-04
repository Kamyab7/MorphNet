//go:build linux

package netroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

const clientDevice = "mn-client"
const clientTable = "morphnet_client"

type uplink struct{ Destination, Device, Gateway string }

func snapshot(r runner, endpoints []string) ([]uplink, error) {
	links := []uplink{}
	for _, ip := range endpoints {
		b, e := r.Run(cmd("ip", "-j", "route", "get", ip))
		if e != nil {
			return nil, ErrSetup
		}
		var rows []struct {
			Dev     string `json:"dev"`
			Gateway string `json:"gateway"`
		}
		if json.Unmarshal(b, &rows) != nil || len(rows) != 1 || rows[0].Dev == "" || rows[0].Dev == clientDevice {
			return nil, ErrSetup
		}
		links = append(links, uplink{ip, rows[0].Dev, rows[0].Gateway})
	}
	return links, nil
}
func mainRoutes(r runner) (string, error) {
	result := ""
	for _, family := range []string{"-4", "-6"} {
		b, e := r.Run(cmd("ip", family, "-j", "route", "show", "table", "main"))
		if e != nil {
			return "", ErrSetup
		}
		var rows []map[string]any
		if json.Unmarshal(b, &rows) != nil {
			return "", ErrSetup
		}
		filtered := rows[:0]
		for _, row := range rows {
			if row["dev"] == clientDevice {
				continue
			}
			filtered = append(filtered, row)
			delete(row, "expires")
			delete(row, "age")
			delete(row, "cache")
		}
		b, _ = json.Marshal(filtered)
		result += string(b)
	}
	return result, nil
}
func configureClient(r runner, t *transaction, req Request) (*os.File, []uplink, error) {
	if req.Validate() != nil {
		return nil, nil, ErrSetup
	}
	if e := ensureFree(r, clientDevice, clientTable, "10000"); e != nil {
		return nil, nil, e
	}
	links, e := snapshot(r, req.Endpoints)
	if e != nil {
		return nil, nil, e
	}
	f, e := openTUN(clientDevice)
	if e != nil {
		return nil, nil, e
	}
	fail := func(e error) (*os.File, []uplink, error) { _ = t.Close(); f.Close(); return nil, nil, e }
	for _, c := range []command{
		cmd("ip", "link", "set", "dev", clientDevice, "mtu", "1280"),
		cmd("ip", "addr", "add", req.IPv4+"/32", "dev", clientDevice),
		cmd("ip", "-6", "addr", "add", req.IPv6+"/128", "dev", clientDevice, "nodad"),
		cmd("ip", "link", "set", "dev", clientDevice, "up"),
	} {
		if _, e = r.Run(c); e != nil {
			return fail(ErrSetup)
		}
	}
	// Routes disappear with the nonpersistent device. Explicit route undos also
	// cover endpoint entries which belong to the uplink, rather than the TUN.
	for _, link := range links {
		family := "-4"
		if strings.Contains(link.Destination, ":") {
			family = "-6"
		}
		args := []string{family, "route", "add", link.Destination, "table", "51889"}
		if link.Gateway != "" {
			args = append(args, "via", link.Gateway)
		}
		args = append(args, "dev", link.Device)
		undo := cmd("ip", family, "route", "del", link.Destination, "table", "51889")
		if e = t.apply(cmd("ip", args...), undo); e != nil {
			return fail(e)
		}
	}
	if _, e = r.Run(cmd("ip", "-4", "route", "add", "default", "dev", clientDevice, "src", req.IPv4, "table", "51889")); e != nil {
		return fail(ErrSetup)
	}
	if e = t.apply(cmd("ip", "-6", "route", "add", "unreachable", "default", "table", "51889"), cmd("ip", "-6", "route", "del", "unreachable", "default", "table", "51889")); e != nil {
		return fail(e)
	}
	// The output guard makes earlier custom routes and interface loss fail closed
	// until rollback. Loopback and the pinned server IPs are the only exceptions.
	v4, v6 := []string{}, []string{}
	for _, ip := range req.Endpoints {
		if strings.Contains(ip, ":") {
			v6 = append(v6, ip)
		} else {
			v4 = append(v4, ip)
		}
	}
	rules := fmt.Sprintf("create table inet %s\ntable inet %s { chain output { type filter hook output priority -150; policy accept; oifname lo accept; oifname %q accept; ", clientTable, clientTable, clientDevice)
	if len(v4) > 0 {
		rules += "ip daddr { " + strings.Join(v4, ", ") + " } accept; "
	}
	if len(v6) > 0 {
		rules += "ip6 daddr { " + strings.Join(v6, ", ") + " } accept; "
	}
	rules += "ip6 daddr { fe80::/10, ff02::/16 } ip6 hoplimit 255 icmpv6 type { nd-neighbor-solicit, nd-neighbor-advert, nd-router-solicit } accept; counter drop; }\n}\n"
	if e = t.apply(command{Tool: "nft", Args: []string{"-f", "-"}, Input: rules}, cmd("nft", "delete", "table", "inet", clientTable)); e != nil {
		return fail(e)
	}
	for _, family := range []string{"-4", "-6"} {
		if e = t.apply(cmd("ip", family, "rule", "add", "priority", "10000", "lookup", "51889"), cmd("ip", family, "rule", "del", "priority", "10000", "lookup", "51889")); e != nil {
			return fail(e)
		}
	}
	for _, c := range []command{
		cmd("resolvectl", "dns", clientDevice, "1.1.1.1", "9.9.9.9"),
		cmd("resolvectl", "domain", clientDevice, "~."),
		cmd("resolvectl", "default-route", clientDevice, "yes"),
	} {
		if e = t.apply(c, cmd("resolvectl", "revert", clientDevice)); e != nil {
			return fail(e)
		}
	}
	return f, links, nil
}

// Device is the unprivileged bridge to a single authenticated helper connection.
// A closed helper connection or transport immediately tears down the bridge.
type Device struct {
	conn   net.Conn
	done   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	err    error
	cancel context.CancelFunc
}

func (d *Device) Done() <-chan struct{} { return d.done }
func (d *Device) Err() error            { d.mu.Lock(); defer d.mu.Unlock(); return d.err }
func (d *Device) stop(err error) {
	d.once.Do(func() {
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
		if d.cancel != nil {
			d.cancel()
		}
		d.conn.Close()
		close(d.done)
	})
}
func (d *Device) Close() error { d.stop(nil); return nil }

func Activate(ctx context.Context, req Request, p morphweft.PacketSession) (*Device, error) {
	if req.Validate() != nil {
		return nil, ErrSetup
	}
	c, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "unix", SocketPath)
	if e != nil {
		return nil, ErrHelper
	}
	// Check the server's credentials too: a user's fake socket must not receive packets.
	if !rootPeer(c) {
		c.Close()
		return nil, ErrHelper
	}
	ctx, cancel := context.WithCancel(ctx)
	d := &Device{conn: c, done: make(chan struct{}), cancel: cancel}
	go func() {
		select {
		case <-ctx.Done():
			d.stop(nil)
		case <-d.done:
		}
	}()
	c.SetDeadline(time.Now().Add(25 * time.Second))
	b, _ := json.Marshal(req)
	if writeFrame(c, b) != nil {
		d.Close()
		return nil, ErrHelper
	}
	b, e = readFrame(c, 4096)
	if e != nil || string(b) != "ready" {
		d.Close()
		return nil, ErrSetup
	}
	c.SetDeadline(time.Time{})
	go func() {
		for {
			b, e := readFrame(c, MTU)
			if e != nil {
				d.stop(ErrLost)
				return
			}
			if e = p.WritePacket(ctx, b); e != nil && !errors.Is(e, morphweft.ErrQueueFull) && !errors.Is(e, morphweft.ErrPacket) {
				d.stop(ErrLost)
				return
			}
		}
	}()
	go func() {
		for {
			b, e := p.ReadPacket(ctx)
			if e != nil {
				d.stop(ErrLost)
				return
			}
			if writeFrame(c, b) != nil {
				d.stop(ErrLost)
				return
			}
		}
	}()
	return d, nil
}

// Package netroute connects MorphWeft's packet boundary to operating-system networking.
// Privileged configuration is deliberately limited to the fixed MorphNet resources.
package netroute

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

const SocketPath = "/run/morphnet/helper.sock"
const Pool4 = "10.89.0.0/24"
const Pool6 = "fd53:4d4e:1::/64"
const MTU = 1280

var ErrSetup = errors.New("Linux routing setup failed; check helper service, systemd-resolved, and reserved routing resources")
var ErrHelper = errors.New("Linux routing helper unavailable or unauthorized; install and configure morphnet-helper.service")
var ErrLost = errors.New("device routing stopped; reconnect after checking the uplink and helper")

// Request contains no credentials, executable names, interface names, or commands.
// Only the default MorphWeft address pools are supported by the Linux adapter.
type Request struct {
	IPv4      string   `json:"ipv4"`
	IPv6      string   `json:"ipv6"`
	Endpoints []string `json:"endpoints"`
}

func (r Request) Validate() error {
	a, e := netip.ParseAddr(r.IPv4)
	b, f := netip.ParseAddr(r.IPv6)
	p4 := netip.MustParsePrefix(Pool4)
	p6 := netip.MustParsePrefix(Pool6)
	if e != nil || f != nil || !p4.Contains(a) || !p6.Contains(b) || a.Compare(p4.Addr().Next()) <= 0 || b.Compare(p6.Addr().Next()) <= 0 || a == netip.MustParseAddr("10.89.0.255") || len(r.Endpoints) < 1 || len(r.Endpoints) > 8 {
		return ErrSetup
	}
	for _, s := range r.Endpoints {
		a, e := netip.ParseAddr(s)
		if e != nil || a.Is4In6() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.String() != s {
			return ErrSetup
		}
	}
	return nil
}

// ResolveEndpoint pins one concrete address for the lifetime of a connection.
// Reconnection is required to pick up DNS or uplink changes. Prefer IPv4.
func ResolveEndpoint(ctx context.Context, endpoint string) (string, string, error) {
	host, port, e := net.SplitHostPort(endpoint)
	if e != nil {
		return "", "", ErrSetup
	}
	n, e := strconv.Atoi(port)
	if e != nil || n < 1 || n > 65535 {
		return "", "", ErrSetup
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil || len(ips) == 0 {
		return "", "", errors.New("cannot resolve server endpoint before routing activation")
	}
	chosen := ips[0].Unmap()
	for _, a := range ips {
		if a.Is4() {
			chosen = a
			break
		}
	}
	return net.JoinHostPort(chosen.String(), port), chosen.String(), nil
}
func writeFrame(w io.Writer, p []byte) error {
	if len(p) == 0 || len(p) > 4096 {
		return ErrSetup
	}
	b := make([]byte, len(p)+2)
	binary.BigEndian.PutUint16(b, uint16(len(p)))
	copy(b[2:], p)
	for len(b) > 0 {
		n, e := w.Write(b)
		if e != nil {
			return e
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		b = b[n:]
	}
	return nil
}
func readFrame(r io.Reader, limit int) ([]byte, error) {
	var h [2]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return nil, e
	}
	n := int(binary.BigEndian.Uint16(h[:]))
	if n == 0 || n > limit {
		return nil, ErrSetup
	}
	p := make([]byte, n)
	_, e := io.ReadFull(r, p)
	return p, e
}
func decodeRequest(p []byte) (Request, error) {
	var r Request
	d := json.NewDecoder(strings.NewReader(string(p)))
	d.DisallowUnknownFields()
	if d.Decode(&r) != nil {
		return r, ErrSetup
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return r, ErrSetup
	}
	return r, r.Validate()
}

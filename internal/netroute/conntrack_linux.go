//go:build linux

package netroute

import (
	"net/netip"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// A private conntrack mark identifies only flows admitted from mn-server.
// Clear these on lease reuse so NAT state cannot deliver an old owner's flow
// to the next owner of that address. Never flush the global conntrack table.
const conntrackMark uint32 = 0x4d4e0001

type ownedFlows struct{ address netip.Addr }

func (f ownedFlows) MatchConntrackFlow(flow *netlink.ConntrackFlow) bool {
	a, ok := netip.AddrFromSlice(flow.Forward.SrcIP)
	if !ok {
		return false
	}
	a = a.Unmap()
	return flow.Mark == conntrackMark && netip.MustParsePrefix(Pool4).Contains(a) && (!f.address.IsValid() || a == f.address)
}
func clearConntrack(address netip.Addr) error {
	h, e := netlink.NewHandle(unix.NETLINK_NETFILTER)
	if e != nil {
		return ErrSetup
	}
	defer h.Close()
	if h.SetSocketTimeout(3*time.Second) != nil {
		return ErrSetup
	}
	_, e = h.ConntrackDeleteFilters(netlink.ConntrackTable, netlink.InetFamily(unix.AF_INET), ownedFlows{address})
	if e != nil {
		return ErrSetup
	}
	return nil
}

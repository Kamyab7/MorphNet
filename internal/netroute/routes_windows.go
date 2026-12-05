package netroute

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"unsafe"

	"github.com/Kamyab7/MorphNet/internal/winutil"
	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

const windowsAdapterName = "MorphNet"

var adapterGUID = windows.GUID{Data1: 0x684d4e54, Data2: 0x6d6f, Data3: 0x7270, Data4: [8]byte{0x89, 0x10, 0x4d, 0x6f, 0x72, 0x70, 0x68, 0x31}}

// Only endpoint routes on uplinks need a journal. Addresses, DNS and tunnel
// routes belong exclusively to the dedicated ephemeral Wintun adapter.
type windowsRoute struct {
	Interface   string       `json:"interface"`
	Destination netip.Prefix `json:"destination"`
	NextHop     netip.Addr   `json:"nextHop"`
	Metric      uint32       `json:"metric"`
}
type windowsJournal struct {
	Version int            `json:"version"`
	Routes  []windowsRoute `json:"routes"`
}

func journalPath() (string, error) {
	dir, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		return "", err
	}
	dir = filepath.Join(dir, "MorphNet")
	// Create the recovery directory with a protected ACL and trusted owner in one
	// operation. Never adopt a user-owned ProgramData directory: its owner could
	// restore write access even after we replace its DACL.
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return "", err
	}
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return "", err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err = windows.CreateDirectory(name, &sa); err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return "", err
	}
	existing, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return "", err
	}
	owner, _, err := existing.Owner()
	if err != nil {
		return "", err
	}
	if !owner.IsWellKnown(windows.WinLocalSystemSid) && !owner.IsWellKnown(windows.WinBuiltinAdministratorsSid) {
		return "", errors.New("MorphNet recovery directory has an untrusted owner")
	}
	if err = winutil.Protect(dir, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"); err != nil {
		return "", err
	}
	return filepath.Join(dir, "routing.json"), nil
}
func saveWindowsJournal(path string, j windowsJournal) error {
	data, err := json.Marshal(j)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), "routing-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	return winutil.Replace(f.Name(), path)
}
func (r windowsRoute) luid() (winipcfg.LUID, error) {
	guid, err := windows.GUIDFromString(r.Interface)
	if err != nil {
		return 0, err
	}
	return winipcfg.LUIDFromGUID(&guid)
}
func (r windowsRoute) remove() error {
	luid, err := r.luid()
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	row, err := luid.Route(r.Destination, r.NextHop)
	if errors.Is(err, windows.ERROR_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	// Never delete a replacement route with different settings.
	if row.Metric != r.Metric || row.Protocol != winipcfg.RouteProtocolNetMgmt {
		return errors.New("owned endpoint route changed; manual recovery required")
	}
	return row.Delete()
}
func decodeWindowsJournal(data []byte) (windowsJournal, error) {
	var j windowsJournal
	if len(data) > 16384 {
		return j, errors.New("oversized routing recovery journal")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&j) != nil || j.Version != 1 || len(j.Routes) > 8 {
		return j, errors.New("invalid Windows routing recovery journal")
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return j, errors.New("invalid trailing recovery data")
	}
	for _, r := range j.Routes {
		_, err := windows.GUIDFromString(r.Interface)
		if err != nil || !r.Destination.IsValid() || r.Destination != r.Destination.Masked() || r.Destination.Bits() != r.Destination.Addr().BitLen() || !r.NextHop.IsValid() || r.NextHop.Is4() != r.Destination.Addr().Is4() || r.Metric != 0 {
			return j, errors.New("invalid recovery route")
		}
	}
	return j, nil
}
func recoverWindowsRoutes(j windowsJournal, remove func(windowsRoute) error) error {
	var result error
	for _, r := range j.Routes {
		result = errors.Join(result, remove(r))
	}
	return result
}
func recoverWindows(path string) error {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var result error
	if err == nil {
		j, e := decodeWindowsJournal(data)
		if e != nil {
			return e
		}
		result = recoverWindowsRoutes(j, windowsRoute.remove)
	}
	// An adapter with the reserved name but another GUID is never touched.
	adapter, ae := wintun.OpenAdapter(windowsAdapterName)
	if ae == nil {
		defer adapter.Close()
		luid := winipcfg.LUID(adapter.LUID())
		guid, e := luid.GUID()
		if e != nil {
			return errors.Join(result, e)
		}
		if *guid != adapterGUID {
			return errors.Join(result, errors.New("MorphNet adapter name is in use"))
		}
		result = errors.Join(result, luid.FlushRoutes(windows.AF_UNSPEC), luid.FlushDNS(windows.AF_INET), luid.FlushDNS(windows.AF_INET6), luid.FlushIPAddresses(windows.AF_UNSPEC))
	} else if !errors.Is(ae, windows.ERROR_FILE_NOT_FOUND) && !errors.Is(ae, windows.ERROR_NOT_FOUND) {
		result = errors.Join(result, ae)
	}
	if result != nil {
		return result
	} // Keep all recovery evidence until every undo succeeds.
	if err = os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Route snapshots exclude only our adapter and journaled endpoint routes. Route
// age/lifetime are deliberately omitted; uplink metric and operational state are included.
func routeSnapshot(exclude winipcfg.LUID, owned []windowsRoute) (string, error) {
	rows, err := winipcfg.GetIPForwardTable2(windows.AF_UNSPEC)
	if err != nil {
		return "", err
	}
	var keys []string
	for _, r := range rows {
		if r.InterfaceLUID == exclude {
			continue
		}
		skip := false
		for _, o := range owned {
			l, e := o.luid()
			if e == nil && l == r.InterfaceLUID && o.Destination == r.DestinationPrefix.Prefix() && o.NextHop == r.NextHop.Addr() && o.Metric == r.Metric {
				skip = true
				break
			}
		}
		if skip {
			continue
		}
		iface, e := r.InterfaceLUID.IPInterface(r.DestinationPrefix.RawPrefix.Family)
		if e != nil {
			return "", e
		}
		link, e := r.InterfaceLUID.Interface()
		if e != nil {
			return "", e
		}
		keys = append(keys, fmt.Sprintf("%d/%s/%s/%d/%d/%d", r.InterfaceLUID, r.DestinationPrefix.Prefix(), r.NextHop.Addr(), r.Metric, iface.Metric, link.OperStatus))
	}
	sort.Strings(keys)
	data, _ := json.Marshal(keys)
	return string(data), nil
}
func endpointRoutes(req Request) ([]windowsRoute, error) {
	rows, err := winipcfg.GetIPForwardTable2(windows.AF_UNSPEC)
	if err != nil {
		return nil, err
	}
	var result []windowsRoute
	for _, value := range req.Endpoints {
		ip := netip.MustParseAddr(value)
		var best *winipcfg.MibIPforwardRow2
		bestBits := -1
		var metric uint64
		for i := range rows {
			r := &rows[i]
			prefix := r.DestinationPrefix.Prefix()
			if !prefix.Contains(ip) {
				continue
			}
			iface, e := r.InterfaceLUID.IPInterface(r.DestinationPrefix.RawPrefix.Family)
			if e != nil {
				continue
			}
			link, e := r.InterfaceLUID.Interface()
			if e != nil || link.OperStatus != winipcfg.IfOperStatusUp {
				continue
			}
			cost := uint64(r.Metric) + uint64(iface.Metric)
			if prefix.Bits() > bestBits || (prefix.Bits() == bestBits && cost < metric) {
				best = r
				bestBits = prefix.Bits()
				metric = cost
			}
		}
		if best == nil {
			return nil, errors.New("no uplink route for server endpoint")
		}
		guid, e := best.InterfaceLUID.GUID()
		if e != nil {
			return nil, e
		}
		if *guid == adapterGUID {
			return nil, ErrSetup
		}
		// Existing host routes already pin this endpoint; do not claim or change them.
		if bestBits == ip.BitLen() {
			continue
		}
		route := windowsRoute{Interface: guid.String(), Destination: netip.PrefixFrom(ip, ip.BitLen()), NextHop: best.NextHop.Addr(), Metric: 0}
		result = append(result, route)
	}
	return result, nil
}

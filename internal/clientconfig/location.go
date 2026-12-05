package clientconfig

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/netip"
	"time"
)

type locator struct {
	lookup func(context.Context, string, string) ([]netip.Addr, error)
	client *http.Client
}

var defaultLocator = locator{
	lookup: net.DefaultResolver.LookupNetIP,
	client: &http.Client{
		Timeout:       4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	},
}

// DetectCountry sends only the resolved public server IP to country.is.
// Unknown locations and lookup failures return an empty country, allowing saves offline.
func DetectCountry(ctx context.Context, endpoint string) string {
	return defaultLocator.country(ctx, endpoint)
}

func (l locator) country(ctx context.Context, endpoint string) string {
	host, _, err := net.SplitHostPort(endpoint)
	if err != nil {
		return ""
	}
	ips, err := l.lookup(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		return ""
	}
	// Match the connection client's preference for IPv4.
	ip := ips[0].Unmap()
	for _, candidate := range ips {
		if candidate.Is4() {
			ip = candidate
			break
		}
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return ""
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.country.is/"+ip.String(), nil)
	if err != nil {
		return ""
	}
	response, err := l.client.Do(request)
	if err != nil {
		return ""
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	var result struct {
		IP      string `json:"ip"`
		Country string `json:"country"`
	}
	if json.NewDecoder(io.LimitReader(response.Body, 4096)).Decode(&result) != nil || !countryCode.MatchString(result.Country) {
		return ""
	}
	returnedIP, err := netip.ParseAddr(result.IP)
	if err != nil || returnedIP.Unmap() != ip {
		return ""
	}
	return result.Country
}

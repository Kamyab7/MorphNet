package clientconfig

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCountryLookup(t *testing.T) {
	for _, test := range []struct {
		name, addresses, body, want string
		status                      int
	}{
		{"IPv4 preference", "2606:4700:4700::1111,1.1.1.1", `{"ip":"1.1.1.1","country":"AU"}`, "AU", 200},
		{"IPv6", "2606:4700:4700::1111", `{"ip":"2606:4700:4700::1111","country":"US"}`, "US", 200},
		{"unknown location", "1.1.1.1", `{"ip":"1.1.1.1","country":null}`, "", 200},
		{"bad country", "1.1.1.1", `{"ip":"1.1.1.1","country":"INVALID"}`, "", 200},
		{"wrong IP", "1.1.1.1", `{"ip":"8.8.8.8","country":"US"}`, "", 200},
		{"malformed JSON", "1.1.1.1", `broken`, "", 200},
		{"rate limited", "1.1.1.1", `{}`, "", 429},
	} {
		t.Run(test.name, func(t *testing.T) {
			l := locator{
				lookup: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
					if host != "vpn.example.com" || network != "ip" {
						t.Fatal("unexpected DNS lookup")
					}
					var ips []netip.Addr
					for _, ip := range strings.Split(test.addresses, ",") {
						ips = append(ips, netip.MustParseAddr(ip))
					}
					return ips, nil
				},
				client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					if r.URL.Scheme != "https" || r.URL.Host != "api.country.is" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
						t.Fatal("unexpected geolocation request")
					}
					if _, err := netip.ParseAddr(strings.TrimPrefix(r.URL.Path, "/")); err != nil {
						t.Fatal("request must contain only an IP")
					}
					return &http.Response{StatusCode: test.status, Body: io.NopCloser(strings.NewReader(test.body)), Header: make(http.Header)}, nil
				})},
			}
			if got := l.country(context.Background(), "vpn.example.com:8443"); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestLocalAddressesDoNotLeaveDevice(t *testing.T) {
	for _, address := range []string{"127.0.0.1", "10.0.0.1", "192.168.1.1", "169.254.1.1", "::1", "fd00::1", "fe80::1", "0.0.0.0", "224.0.0.1"} {
		l := locator{
			lookup: func(context.Context, string, string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(address)}, nil
			},
			client: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				t.Fatal("local IP sent to geolocation service")
				return nil, errors.New("unexpected request")
			})},
		}
		if got := l.country(context.Background(), "local.example.com:8443"); got != "" {
			t.Fatal("local IP received a country")
		}
	}
}

func TestLookupFailures(t *testing.T) {
	l := locator{lookup: func(context.Context, string, string) ([]netip.Addr, error) { return nil, errors.New("DNS unavailable") }}
	if got := l.country(context.Background(), "vpn.example.com:8443"); got != "" {
		t.Fatal("DNS failure received a country")
	}
	l.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("1.1.1.1")}, nil
	}
	l.client = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if got := l.country(ctx, "vpn.example.com:8443"); got != "" {
		t.Fatal("timed-out request received a country")
	}
}

func TestDetectionHappensAfterSave(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &Store{}
	calls := 0
	s.Locate = func(ctx context.Context, endpoint string) string {
		calls++
		if endpoint != "vpn.example.com:8443" {
			t.Fatal("lookup received more than server endpoint")
		}
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 4*time.Second {
			t.Fatal("lookup is not bounded")
		}
		saved, err := s.List()
		if err != nil || len(saved.Profiles) != 1 {
			t.Fatal("config was not saved before detection", err)
		}
		return "NL"
	}
	value := invitation(t, "vpn.example.com:8443")
	got, err := s.Save("VPN", "", value)
	if err != nil || got.Profiles[0].Country != "" || calls != 0 {
		t.Fatal("saving must not wait for detection", err)
	}
	got, err = s.Detect(got.Selected)
	if err != nil || got.Profiles[0].Country != "NL" || calls != 1 {
		t.Fatal("detected flag not saved", err)
	}
	if _, err = s.Detect("missing"); err == nil || calls != 1 {
		t.Fatal("missing profile triggered lookup")
	}
	s.Locate = func(context.Context, string) string { return "" }
	got, err = s.Detect(got.Selected)
	if err != nil || got.Profiles[0].Country != "NL" {
		t.Fatal("failed detection changed saved config", err)
	}
}

func TestDetectionPreservesConcurrentChanges(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &Store{}
	first, err := s.Save("One", "", invitation(t, "one.example.com:8443"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Save("Two", "", invitation(t, "two.example.com:8443"))
	if err != nil {
		t.Fatal(err)
	}
	s.Locate = func(context.Context, string) string {
		if _, err := s.Select(second.Selected); err != nil {
			t.Fatal(err)
		}
		return "NL"
	}
	got, err := s.Detect(first.Selected)
	if err != nil || got.Selected != second.Selected || got.Profiles[0].Country != "NL" || len(got.Profiles) != 2 {
		t.Fatal("detection changed selection", err)
	}
	s.Locate = func(context.Context, string) string {
		if _, err := s.Delete(first.Selected); err != nil {
			t.Fatal(err)
		}
		return "NL"
	}
	if _, err := s.Detect(first.Selected); err == nil {
		t.Fatal("updated deleted config")
	}
	got, err = s.List()
	if err != nil || len(got.Profiles) != 1 || got.Selected != second.Selected {
		t.Fatal("detection restored deleted config", err)
	}
}

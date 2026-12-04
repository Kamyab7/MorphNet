package connection

import (
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func testProfile() Profile {
	return Profile{Endpoint: "vpn.example.com:8443", Fingerprint: strings.Repeat("ab", 32), Token: base64.RawURLEncoding.EncodeToString(make([]byte, 32))}
}
func TestRoundTripAndRedaction(t *testing.T) {
	p := testProfile()
	value, err := Encode(p)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := Parse(value)
	if err != nil || parsed != p {
		t.Fatal("round trip failed", err)
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		if strings.Contains(fmt.Sprintf(format, p), p.Token) {
			t.Fatal("credential exposed by formatting")
		}
	}
	for _, host := range []string{"127.0.0.1:8443", "localhost:8443", "[::1]:8443", "vpn.example.com:443"} {
		p.Endpoint = host
		if _, err := Encode(p); err != nil {
			t.Errorf("valid endpoint %s: %v", host, err)
		}
	}
}
func TestInvalidEndpoints(t *testing.T) {
	for _, endpoint := range []string{"", ":8443", "0.0.0.0:8443", "[::]:8443", "https://host:443", "host:0", "host:65536", "host:00443", "user@host:443", "host/path:443", "host:443?token=secret", "-host:443", "foo..bar:443", "[fe80::1%eth0]:443", "224.0.0.1:443"} {
		t.Run(endpoint, func(t *testing.T) {
			p := testProfile()
			p.Endpoint = endpoint
			if p.Validate() == nil {
				t.Fatal("accepted invalid endpoint")
			}
		})
	}
}
func TestRejectMalformedAndUnsupported(t *testing.T) {
	p := testProfile()
	valid, _ := Encode(p)
	raw := func(payload string) string { return prefix + base64.RawURLEncoding.EncodeToString([]byte(payload)) }
	cases := []string{"", strings.Replace(valid, "v1/", "v2/", 1), valid + "=", valid + "#fragment", valid + "?query", strings.Repeat("x", MaxLength+1), prefix + "!", raw(`null`), raw(`{}`), raw(`{"endpoint":"localhost:8443","extra":true}`), raw(`{} {}`)}
	for _, value := range cases {
		if _, err := Parse(value); err == nil {
			t.Fatal("accepted malformed string")
		}
	}
	p.Token = "secret-token"
	if _, err := Encode(p); err == nil || strings.Contains(err.Error(), p.Token) {
		t.Fatal("invalid token accepted or exposed")
	}
	p = testProfile()
	p.Fingerprint = "secret-fingerprint"
	if _, err := Encode(p); err == nil || strings.Contains(err.Error(), p.Fingerprint) {
		t.Fatal("invalid fingerprint accepted or exposed")
	}
	canonical, _ := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(valid, prefix))
	duplicate := strings.Replace(string(canonical), `"endpoint":`, `"endpoint":"localhost:443","endpoint":`, 1)
	if _, err := Parse(raw(duplicate)); err == nil {
		t.Fatal("duplicate field accepted")
	}
}
func FuzzParse(f *testing.F) {
	p, _ := Encode(testProfile())
	f.Add(p)
	f.Add("morphnet://v2/nope")
	f.Fuzz(func(t *testing.T, value string) {
		p, err := Parse(value)
		if err == nil {
			encoded, err := Encode(p)
			if err != nil || encoded != value {
				t.Fatal("noncanonical profile accepted")
			}
		}
	})
}

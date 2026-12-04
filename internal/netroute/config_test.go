package netroute

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
)

func validRequest() Request {
	return Request{IPv4: "10.89.0.2", IPv6: "fd53:4d4e:1::2", Endpoints: []string{"192.0.2.1"}}
}
func TestRequestRejection(t *testing.T) {
	good := validRequest()
	if good.Validate() != nil {
		t.Fatal("valid request rejected")
	}
	for _, b := range []string{
		`{"ipv4":"10.89.0.2","ipv6":"fd53:4d4e:1::2","endpoints":["192.0.2.1"],"command":"sh"}`,
		`{"ipv4":"127.0.0.1","ipv6":"fd53:4d4e:1::2","endpoints":["192.0.2.1"]}`,
		`{"ipv4":"10.89.0.1","ipv6":"fd53:4d4e:1::2","endpoints":["192.0.2.1"]}`,
		`{"ipv4":"10.89.0.2","ipv6":"::1","endpoints":["192.0.2.1"]}`,
		`{"ipv4":"10.89.0.2","ipv6":"fd53:4d4e:1::2","endpoints":["192.0.2.1;sh"]}`,
		`{"ipv4":"10.89.0.2","ipv6":"fd53:4d4e:1::2","endpoints":["::ffff:192.0.2.1"]}`,
		`{"ipv4":"10.89.0.2","ipv6":"fd53:4d4e:1::2","endpoints":["fe80::1"]}`,
		`{"ipv4":"10.89.0.2","ipv6":"fd53:4d4e:1::2","endpoints":[]}`,
		`{} {}`, `null`,
	} {
		if _, e := decodeRequest([]byte(b)); e == nil {
			t.Fatalf("accepted malformed request %q", b)
		}
	}
}
func TestFramesBounded(t *testing.T) {
	var b bytes.Buffer
	p := bytes.Repeat([]byte{7}, MTU)
	if e := writeFrame(&b, p); e != nil {
		t.Fatal(e)
	}
	got, e := readFrame(&b, MTU)
	if e != nil || !bytes.Equal(got, p) {
		t.Fatal("frame corrupt", e)
	}
	for _, n := range []int{0, MTU + 1, 65535} {
		h := make([]byte, 2)
		binary.BigEndian.PutUint16(h, uint16(n))
		if _, e := readFrame(bytes.NewReader(h), MTU); e == nil {
			t.Fatal("accepted bad size", n)
		}
	}
	if _, e := readFrame(bytes.NewReader([]byte{0}), MTU); e == nil {
		t.Fatal("accepted short header")
	}
}
func TestResolvePinsLiteral(t *testing.T) {
	s, ip, e := ResolveEndpoint(context.Background(), "127.0.0.1:8443")
	if e != nil || s != "127.0.0.1:8443" || ip != "127.0.0.1" {
		t.Fatal(s, ip, e)
	}
}

// Package morphweft implements the experimental MorphWeft v1 UDP packet
// transport. It exposes raw IP packets; it does not create TUN devices or routes.
// This implementation has not received an independent security review.
package morphweft

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol"
)

const ID = "morphweft-v1"
const MTU = 1280
const MaxDatagram = 1232
const SoftRecordLimit uint64 = 1 << 20
const HardRecordLimit uint64 = 1 << 32

var (
	ErrConfig    = errors.New("invalid MorphWeft configuration")
	ErrRecord    = errors.New("invalid MorphWeft record")
	ErrReplay    = errors.New("replayed or stale MorphWeft record")
	ErrPacket    = errors.New("invalid IP packet or lease address")
	ErrQueueFull = errors.New("MorphWeft packet queue is full")
	ErrClosed    = errors.New("MorphWeft transport is closed")
	ErrNotReady  = errors.New("MorphWeft transport is not ready")
	ErrExpired   = errors.New("MorphWeft grant expired")
	ErrKeyLimit  = errors.New("MorphWeft traffic key record limit reached")
	ErrHandshake = errors.New("MorphWeft UDP activation timed out")
	ErrLiveness  = errors.New("MorphWeft peer is no longer responding")
)

type Direction struct {
	Key         string `json:"key"`
	NoncePrefix string `json:"noncePrefix"`
	RoutingTag  string `json:"routingTag"`
}

func (Direction) String() string     { return "MorphWeft direction [credentials redacted]" }
func (d Direction) GoString() string { return d.String() }

type Grant struct {
	Protocol   string    `json:"protocol"`
	ID         string    `json:"grantId"`
	Endpoint   string    `json:"endpoint"`
	IPv4       string    `json:"ipv4"`
	IPv6       string    `json:"ipv6"`
	MTU        int       `json:"mtu"`
	ActivateBy time.Time `json:"activateBy"`
	ExpiresAt  time.Time `json:"expiresAt"`
	C2S        Direction `json:"c2s"`
	S2C        Direction `json:"s2c"`
}

func (Grant) String() string     { return "MorphWeft grant [credentials redacted]" }
func (g Grant) GoString() string { return g.String() }

func decodeJSON(data json.RawMessage, output any) error {
	if len(data) == 0 || len(data) > 16384 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return ErrConfig
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(output) != nil {
		return ErrConfig
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return ErrConfig
	}
	return nil
}
func secret(size int) string {
	b := make([]byte, size)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
func decodeSecret(value string, size int) ([]byte, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || len(b) != size || base64.RawURLEncoding.EncodeToString(b) != value {
		return nil, ErrConfig
	}
	return b, nil
}
func endpointValid(value string) bool {
	if len(value) > 300 {
		return false
	}
	host, port, err := net.SplitHostPort(value)
	n, e := strconv.Atoi(port)
	if err != nil || e != nil || host == "" || n < 1 || n > 65535 || port != strconv.Itoa(n) {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsUnspecified() && !ip.IsMulticast()
	}
	for _, c := range host {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.') {
			return false
		}
	}
	return true
}
func directionValid(d Direction) bool {
	_, a := decodeSecret(d.Key, 32)
	_, b := decodeSecret(d.NoncePrefix, 4)
	_, c := decodeSecret(d.RoutingTag, 16)
	return a == nil && b == nil && c == nil
}
func parseGrant(data json.RawMessage, now time.Time) (Grant, error) {
	var g Grant
	if decodeJSON(data, &g) != nil {
		return g, ErrConfig
	}
	a, e := netip.ParseAddr(g.IPv4)
	b, f := netip.ParseAddr(g.IPv6)
	_, idErr := decodeSecret(g.ID, 16)
	if g.Protocol != ID || g.MTU != MTU || !endpointValid(g.Endpoint) || idErr != nil || e != nil || !a.Is4() || a.IsUnspecified() || a.IsMulticast() || f != nil || !b.Is6() || b.Is4In6() || b.IsUnspecified() || b.IsMulticast() || !directionValid(g.C2S) || !directionValid(g.S2C) || g.C2S.Key == g.S2C.Key || g.C2S.RoutingTag == g.S2C.RoutingTag {
		return Grant{}, ErrConfig
	}
	if !now.Before(g.ActivateBy) || !now.Before(g.ExpiresAt) {
		return Grant{}, ErrExpired
	}
	if !g.ActivateBy.Before(g.ExpiresAt) || g.ExpiresAt.Sub(now) > 11*time.Minute {
		return Grant{}, ErrConfig
	}
	return g, nil
}

type ServerConfig struct {
	Listen     string `json:"listen"`
	Advertise  string `json:"advertise"`
	IPv4Pool   string `json:"ipv4Pool,omitempty"`
	IPv6Pool   string `json:"ipv6Pool,omitempty"`
	MaxClients int    `json:"maxClients,omitempty"`
}

type timing struct {
	activation, keyLife, renewAfter, grace, handshake, keepalive, liveness, tick time.Duration
	retries                                                                      []time.Duration
	softLimit                                                                    uint64
}

func defaults() *timing {
	return &timing{activation: 30 * time.Second, keyLife: 10 * time.Minute, renewAfter: 8 * time.Minute, grace: 5 * time.Second, handshake: 10 * time.Second, keepalive: 15 * time.Second, liveness: 45 * time.Second, tick: 25 * time.Millisecond, retries: []time.Duration{0, 500 * time.Millisecond, 1500 * time.Millisecond, 3500 * time.Millisecond, 7500 * time.Millisecond}, softLimit: SoftRecordLimit}
}

type Factory struct{ times *timing }

func (Factory) ID() string { return ID }
func (f Factory) NewClient() protocol.Client {
	t := f.times
	if t == nil {
		t = defaults()
	}
	return &client{times: t}
}
func (f Factory) NewServer() protocol.Server {
	t := f.times
	if t == nil {
		t = defaults()
	}
	return &serverDriver{times: t}
}

// PacketSession is the adapter boundary used by the Linux TUN implementation.
// WritePacket copies its argument and never blocks on a full transmit queue.
type PacketSession interface {
	protocol.MonitoredSession
	WritePacket(context.Context, []byte) error
	ReadPacket(context.Context) ([]byte, error)
}
type PeerPacket struct {
	ClientID string
	Data     []byte
}
type PacketServer interface {
	protocol.MonitoredSession
	protocol.Provisioner
	WritePacket(context.Context, string, []byte) error
	ReadPacket(context.Context) (PeerPacket, error)
}

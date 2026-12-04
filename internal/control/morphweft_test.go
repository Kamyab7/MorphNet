package control

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

func TestPinnedHTTPSGrantToRealUDPAndRevocation(t *testing.T) {
	server, client, _, cancel, _ := setup(t)
	factory := morphweft.Factory{}
	if err := server.registry.Register(factory); err != nil {
		t.Fatal(err)
	}
	cfg, _ := json.Marshal(morphweft.ServerConfig{Listen: "127.0.0.1:0"})
	session, err := factory.NewServer().Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if err = server.AttachProtocol(factory.ID(), session); err != nil {
		t.Fatal(err)
	}
	if server.AttachProtocol(factory.ID(), session) == nil {
		t.Fatal("duplicate provider attached")
	}
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	controlSession, err := client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := client.NewTunnelConfig(ctx, controlSession.ID, factory.ID())
	if err != nil {
		t.Fatal(err)
	}
	var grant morphweft.Grant
	if json.Unmarshal(raw, &grant) != nil {
		t.Fatal("invalid grant response")
	}
	transport, err := factory.NewClient().Connect(ctx, raw)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	packet := make([]byte, 1280)
	packet[0] = 0x60
	binary.BigEndian.PutUint16(packet[4:], 1240)
	packet[6] = 17
	packet[7] = 64
	source := netip.MustParseAddr(grant.IPv6).As16()
	destination := netip.MustParseAddr("2001:4860:4860::8888").As16()
	copy(packet[8:], source[:])
	copy(packet[24:], destination[:])
	if err = transport.(morphweft.PacketSession).WritePacket(ctx, packet); err != nil {
		t.Fatal(err)
	}
	received, err := session.(morphweft.PacketServer).ReadPacket(ctx)
	if err != nil || received.ClientID != controlSession.ID || !bytes.Equal(received.Data, packet) {
		t.Fatal("HTTPS-to-UDP round trip failed", err)
	}
	if err = client.Disconnect(ctx, controlSession.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = client.NewTunnelConfig(ctx, controlSession.ID, factory.ID()); !errors.Is(err, ErrSessionExpired) {
		t.Fatal("removed session provisioned a grant", err)
	}
	cancel()
	select {
	case <-session.(morphweft.PacketServer).Done():
	case <-time.After(time.Second):
		t.Fatal("control shutdown did not close UDP listener")
	}
}
func TestExpiredControlSessionRevokesTunnel(t *testing.T) {
	server, client, _, _, _ := setup(t)
	factory := morphweft.Factory{}
	_ = server.registry.Register(factory)
	cfg, _ := json.Marshal(morphweft.ServerConfig{Listen: "127.0.0.1:0"})
	transport, err := factory.NewServer().Start(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer transport.Close()
	_ = server.AttachProtocol(factory.ID(), transport)
	session, err := client.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = client.NewTunnelConfig(context.Background(), session.ID, factory.ID()); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.now = func() time.Time { return time.Now().Add(SessionTTL + time.Second) }
	server.mu.Unlock()
	if _, err = client.NewTunnelConfig(context.Background(), session.ID, factory.ID()); !errors.Is(err, ErrSessionExpired) {
		t.Fatal("expired session provisioned a tunnel", err)
	}
	if _, err = client.Refresh(context.Background(), session.ID); !errors.Is(err, ErrSessionExpired) {
		t.Fatal(err)
	}
}
func TestTunnelAPIRequiresAuthenticationAndStrictBody(t *testing.T) {
	_, client, profile, _, _ := setup(t)
	session, err := client.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	profile.Token = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	unauthorized, _ := NewClient(profile)
	defer unauthorized.Close()
	if _, err := unauthorized.NewTunnelConfig(context.Background(), session.ID, morphweft.ID); !errors.Is(err, ErrAuthentication) {
		t.Fatal("unauthenticated grant request allowed", err)
	}
	for _, body := range []string{`null`, `{}`, `{"protocol":"morphweft-v1","unknown":true}`, `{"protocol":"morphweft-v1"} {}`} {
		var output json.RawMessage
		err := client.requestBody(context.Background(), "POST", "/v1/sessions/"+session.ID+"/tunnels", []byte(body), &output)
		if !errors.Is(err, ErrResponse) {
			t.Fatal("invalid request accepted", err)
		}
	}
}

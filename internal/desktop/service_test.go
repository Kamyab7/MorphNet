package desktop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/netroute"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

func server(t *testing.T) (string, *control.Client, context.CancelFunc) {
	t.Helper()
	identity, err := control.LoadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- control.NewServer(identity, nil).Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	profile, err := identity.Profile(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	invitation, err := connection.Encode(profile)
	if err != nil {
		t.Fatal(err)
	}
	client, err := control.NewClient(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return invitation, client, cancel
}
func waitPhase(t *testing.T, s *Service, phase string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Status().Phase == phase {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("wanted %s; got %+v", phase, s.Status())
}
func TestConnectDisconnectAndShutdown(t *testing.T) {
	invitation, client, _ := server(t)
	s := NewService(&protocol.Registry{})
	defer s.ServiceShutdown()
	state := s.Connect(invitation)
	if state.Phase != "connected" || state.Message != "No VPN protocol configured" || len(state.Protocols) != 0 || state.Traffic != (protocol.Stats{}) {
		t.Fatal(state)
	}
	id := s.session
	s.Disconnect()
	if _, err := client.Refresh(context.Background(), id); !errors.Is(err, control.ErrSessionExpired) {
		t.Fatal("disconnect did not delete session", err)
	}
	if s.Connect(invitation).Phase != "connected" {
		t.Fatal("reconnect failed")
	}
	id = s.session
	s.ServiceShutdown()
	if _, err := client.Refresh(context.Background(), id); !errors.Is(err, control.ErrSessionExpired) {
		t.Fatal("shutdown did not delete session", err)
	}
	if s.Connect(invitation).Phase != "error" {
		t.Fatal("connection allowed after shutdown")
	}
}
func TestHeartbeatAndRemovedSession(t *testing.T) {
	invitation, client, _ := server(t)
	s := NewService(nil)
	s.heartbeat = 15 * time.Millisecond
	defer s.ServiceShutdown()
	if state := s.Connect(invitation); state.Phase != "connected" {
		t.Fatal(state)
	}
	id := s.session
	if err := client.Disconnect(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	waitPhase(t, s, "error")
	if s.Status().Traffic != (protocol.Stats{}) {
		t.Fatal("lost connection reported traffic")
	}
}
func TestServerLoss(t *testing.T) {
	invitation, _, cancel := server(t)
	s := NewService(nil)
	s.heartbeat = 15 * time.Millisecond
	defer s.ServiceShutdown()
	if state := s.Connect(invitation); state.Phase != "connected" {
		t.Fatal(state)
	}
	cancel()
	waitPhase(t, s, "error")
}
func TestInvalidInputIsRedacted(t *testing.T) {
	s := NewService(nil)
	state := s.Connect("private-secret-input")
	if state.Phase != "error" || strings.Contains(state.Message, "private-secret-input") {
		t.Fatal("bad input exposed or accepted")
	}
}
func TestCancelPendingConnection(t *testing.T) {
	entered := make(chan struct{}, 1)
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { entered <- struct{}{}; <-r.Context().Done() }))
	defer remote.Close()
	fingerprint := sha256.Sum256(remote.Certificate().Raw)
	p := connection.Profile{Endpoint: strings.TrimPrefix(remote.URL, "https://"), Fingerprint: hex.EncodeToString(fingerprint[:]), Token: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
	invitation, _ := connection.Encode(p)
	s := NewService(nil)
	defer s.ServiceShutdown()
	done := make(chan State, 1)
	go func() { done <- s.Connect(invitation) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request not started")
	}
	s.Disconnect()
	select {
	case state := <-done:
		if state.Phase != "disconnected" {
			t.Fatal("stale result won", state)
		}
	case <-time.After(time.Second):
		t.Fatal("connect did not cancel")
	}
	if s.Status().Phase != "disconnected" {
		t.Fatal("late connection restored state")
	}
}

func TestMorphWeftReadinessIsSeparateFromServerConnectivity(t *testing.T) {
	identity, err := control.LoadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	factory := morphweft.Factory{}
	registry := &protocol.Registry{}
	_ = registry.Register(factory)
	config, _ := json.Marshal(morphweft.ServerConfig{Listen: "127.0.0.1:0"})
	udp, err := factory.NewServer().Start(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	server := control.NewServer(identity, registry)
	if err = server.AttachProtocol(factory.ID(), udp); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	defer func() { cancel(); <-done }()
	p, _ := identity.Profile(listener.Addr().String())
	invitation, _ := connection.Encode(p)
	service := NewService(registry)
	service.heartbeat = 15 * time.Millisecond
	defer service.ServiceShutdown()
	state := service.Connect(invitation)
	if state.Phase != "connected" || state.Tunnel != "ready" || state.Traffic != (protocol.Stats{}) || !strings.Contains(state.Message, "No device routing") {
		t.Fatal(state)
	}
	service.mu.Lock()
	dataSession := service.transport
	service.mu.Unlock()
	if err = dataSession.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if service.Status().Tunnel == "error" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if state = service.Status(); state.Phase != "connected" || state.Tunnel != "error" {
		t.Fatal("data failure changed control connectivity", state)
	}
	service.Disconnect()
	if service.Status().Tunnel != "inactive" {
		t.Fatal("disconnect kept data plane ready")
	}
}

type testDevice struct {
	done chan struct{}
	once sync.Once
}

func (d *testDevice) Close() error          { d.once.Do(func() { close(d.done) }); return nil }
func (d *testDevice) Done() <-chan struct{} { return d.done }
func (d *testDevice) Err() error            { return nil }

func routedServer(t *testing.T) (string, *control.Server) {
	t.Helper()
	identity, e := control.LoadIdentity(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	reg := &protocol.Registry{}
	f := morphweft.Factory{}
	reg.Register(f)
	cfg, _ := json.Marshal(morphweft.ServerConfig{Listen: "127.0.0.1:0"})
	p, e := f.NewServer().Start(context.Background(), cfg)
	if e != nil {
		t.Fatal(e)
	}
	server := control.NewServer(identity, reg)
	server.SetRoutingAvailable(true)
	server.AttachProtocol(morphweft.ID, p)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	})
	profile, _ := identity.Profile(listener.Addr().String())
	inv, _ := connection.Encode(profile)
	return inv, server
}
func TestDeviceRoutingReadinessAndRollback(t *testing.T) {
	for _, failure := range []bool{false, true} {
		t.Run(fmt.Sprint("setupFailure=", failure), func(t *testing.T) {
			inv, _ := routedServer(t)
			reg := &protocol.Registry{}
			reg.Register(morphweft.Factory{})
			s := NewService(reg)
			defer s.ServiceShutdown()
			d := &testDevice{done: make(chan struct{})}
			entered := make(chan struct{})
			release := make(chan struct{})
			result := make(chan State, 1)
			s.activate = func(ctx context.Context, r netroute.Request, p morphweft.PacketSession) (routingDevice, error) {
				if e := r.Validate(); e != nil {
					t.Error(e)
				}
				close(entered)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-release:
				}
				if failure {
					return nil, netroute.ErrSetup
				}
				return d, nil
			}
			go func() { result <- s.Connect(inv) }()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("routing not attempted")
			}
			if state := s.Status(); state.Routing == "active" || state.Phase != "connected" {
				t.Fatal("premature success", state)
			}
			close(release)
			state := <-result
			if state.Tunnel != "ready" || state.Phase != "connected" {
				t.Fatal(state)
			}
			if failure {
				if state.Routing != "error" || strings.Contains(state.Message, "active") {
					t.Fatal("routing failure displayed success", state)
				}
			} else {
				if state.Routing != "active" {
					t.Fatal(state)
				}
				d.Close()
				deadline := time.Now().Add(time.Second)
				for time.Now().Before(deadline) && s.Status().Routing != "error" {
					time.Sleep(time.Millisecond)
				}
				if state = s.Status(); state.Routing != "error" || state.Tunnel != "ready" || state.Phase != "connected" {
					t.Fatal("helper loss conflated states", state)
				}
			}
			s.Disconnect()
			if state = s.Status(); state.Routing != "inactive" {
				t.Fatal("disconnect left routing active", state)
			}
		})
	}
}
func TestDisconnectDuringRoutingSetup(t *testing.T) {
	inv, _ := routedServer(t)
	reg := &protocol.Registry{}
	reg.Register(morphweft.Factory{})
	s := NewService(reg)
	defer s.ServiceShutdown()
	entered := make(chan struct{})
	result := make(chan State, 1)
	s.activate = func(ctx context.Context, _ netroute.Request, _ morphweft.PacketSession) (routingDevice, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go func() { result <- s.Connect(inv) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("routing not attempted")
	}
	s.Disconnect()
	select {
	case state := <-result:
		if state.Phase != "disconnected" || state.Routing != "inactive" {
			t.Fatal("late setup restored active routing", state)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("setup did not cancel")
	}
}

func TestPinningPreservesStrictProtocolValidation(t *testing.T) {
	b, e := pinGrantEndpoint(json.RawMessage(`{"endpoint":"server.example:8443","unknown":"reject-me"}`), "192.0.2.1:8443")
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(b, &fields) != nil || string(fields["unknown"]) != `"reject-me"` || string(fields["endpoint"]) != `"192.0.2.1:8443"` {
		t.Fatal("pinning dropped protocol validation fields")
	}
}

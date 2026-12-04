// Package desktop exposes the control and raw packet transports to the Wails UI.
package desktop

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/protocol"
)

type State struct {
	Phase      string         `json:"phase"`
	Tunnel     string         `json:"tunnel"`
	Endpoint   string         `json:"endpoint"`
	ServerName string         `json:"serverName"`
	Message    string         `json:"message"`
	Protocols  []string       `json:"protocols"`
	Traffic    protocol.Stats `json:"traffic"`
}

func disconnectedState() State {
	return State{Phase: "disconnected", Tunnel: "inactive", Protocols: []string{}}
}

type Service struct {
	mu             sync.Mutex
	state          State
	generation     uint64
	cancel         context.CancelFunc
	client         *control.Client
	session        string
	transport      protocol.Session
	activeProtocol string
	closed         bool
	registry       *protocol.Registry
	heartbeat      time.Duration
}

func NewService(registry *protocol.Registry) *Service {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Service{state: disconnectedState(), registry: registry, heartbeat: control.HeartbeatInterval}
}
func (s *Service) Status() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	state.Protocols = append([]string{}, state.Protocols...)
	if s.transport != nil {
		state.Traffic = s.transport.Stats()
	}
	return state
}
func cleanup(client *control.Client, id string) {
	if client == nil {
		return
	}
	defer client.Close()
	if id != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = client.Disconnect(ctx, id)
	}
}
func closeTransport(session protocol.Session) {
	if session != nil {
		_ = session.Close()
	}
}
func (s *Service) Connect(value string) State {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return State{Phase: "error", Tunnel: "inactive", Message: "Application is shutting down", Protocols: []string{}}
	}
	s.generation++
	generation := s.generation
	if s.cancel != nil {
		s.cancel()
	}
	oldClient, oldSession, oldTransport := s.client, s.session, s.transport
	s.client = nil
	s.session = ""
	s.transport = nil
	s.activeProtocol = ""
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.state = disconnectedState()
	s.state.Phase = "connecting"
	s.mu.Unlock()
	closeTransport(oldTransport)
	cleanup(oldClient, oldSession)
	profile, err := connection.Parse(value)
	var client *control.Client
	var session control.SessionInfo
	if err == nil {
		client, err = control.NewClient(profile)
	}
	if err == nil {
		session, err = client.Connect(ctx)
	}
	s.mu.Lock()
	if generation != s.generation || s.closed {
		s.mu.Unlock()
		cancel()
		cleanup(client, session.ID)
		return s.Status()
	}
	if err != nil {
		cancel()
		s.cancel = nil
		s.state = disconnectedState()
		s.state.Phase = "error"
		s.state.Message = err.Error()
		s.mu.Unlock()
		cleanup(client, session.ID)
		return s.Status()
	}
	available := []string{}
	for _, id := range session.Server.Protocols {
		if _, ok := s.registry.Lookup(id); ok {
			available = append(available, id)
		}
	}
	s.client = client
	s.session = session.ID
	s.state = State{Phase: "connected", Tunnel: "inactive", Endpoint: profile.Endpoint, ServerName: session.Server.Name, Message: "No VPN protocol configured", Protocols: available}
	if len(available) > 0 {
		s.state.Tunnel = "connecting"
		s.state.Message = "Activating raw packet transport…"
	}
	s.mu.Unlock()
	var transport protocol.Session
	var protocolID string
	if len(available) > 0 {
		protocolID = available[0]
		factory, _ := s.registry.Lookup(protocolID)
		driver := factory.NewClient()
		if renewable, ok := driver.(protocol.ConfigRenewingClient); ok {
			renewable.SetConfigRenewer(func(ctx context.Context) (json.RawMessage, error) {
				return client.NewTunnelConfig(ctx, session.ID, protocolID)
			})
		}
		config, configErr := client.NewTunnelConfig(ctx, session.ID, protocolID)
		if configErr == nil {
			transport, configErr = driver.Connect(ctx, config)
		}
		s.mu.Lock()
		if generation != s.generation || s.closed {
			s.mu.Unlock()
			closeTransport(transport)
			return s.Status()
		}
		if configErr != nil {
			s.state.Tunnel = "error"
			s.state.Message = "Raw transport unavailable; server remains connected"
		} else {
			s.transport = transport
			s.activeProtocol = protocolID
			s.state.Tunnel = "ready"
			s.state.Message = "Raw transport ready · No device routing"
		}
		s.mu.Unlock()
	}
	go s.monitor(ctx, generation, client, session.ID, transport, protocolID)
	return s.Status()
}
func (s *Service) monitor(ctx context.Context, generation uint64, client *control.Client, id string, transport protocol.Session, protocolID string) {
	ticker := time.NewTicker(s.heartbeat)
	defer ticker.Stop()
	var done <-chan struct{}
	if monitored, ok := transport.(protocol.MonitoredSession); ok {
		done = monitored.Done()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			done = nil
			s.mu.Lock()
			if generation == s.generation {
				s.state.Tunnel = "error"
				s.state.Message = "Raw transport lost; server remains connected"
			}
			s.mu.Unlock()
		case <-ticker.C:
			session, err := client.Refresh(ctx, id)
			if err != nil {
				s.mu.Lock()
				if generation == s.generation {
					s.generation++
					if s.cancel != nil {
						s.cancel()
					}
					s.cancel = nil
					s.client = nil
					s.session = ""
					s.transport = nil
					s.activeProtocol = ""
					s.state.Phase = "error"
					s.state.Tunnel = "inactive"
					s.state.Message = err.Error()
					s.state.Traffic = protocol.Stats{}
				}
				s.mu.Unlock()
				closeTransport(transport)
				client.Close()
				return
			}
			if renewable, ok := transport.(protocol.RenewalRequester); ok {
				for _, requested := range session.RenewProtocols {
					if requested == protocolID {
						renewable.RequestRenewal()
					}
				}
			}
		}
	}
}
func (s *Service) Disconnect() State {
	s.mu.Lock()
	s.generation++
	if s.cancel != nil {
		s.cancel()
	}
	s.cancel = nil
	client, id, transport := s.client, s.session, s.transport
	s.client = nil
	s.session = ""
	s.transport = nil
	s.activeProtocol = ""
	s.state = disconnectedState()
	s.mu.Unlock()
	closeTransport(transport)
	cleanup(client, id)
	return s.Status()
}
func (s *Service) ServiceShutdown() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.Disconnect()
	return nil
}

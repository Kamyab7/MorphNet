// Package desktop exposes the control-plane client to the Wails frontend.
package desktop

import (
	"context"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/protocol"
)

type State struct {
	Phase      string         `json:"phase"`
	Endpoint   string         `json:"endpoint"`
	ServerName string         `json:"serverName"`
	Message    string         `json:"message"`
	Protocols  []string       `json:"protocols"`
	Traffic    protocol.Stats `json:"traffic"`
}

// Service serializes state transitions while allowing disconnect to cancel a
// pending network request. Every attempt has a generation to reject stale results.
type Service struct {
	mu         sync.Mutex
	state      State
	generation uint64
	cancel     context.CancelFunc
	client     *control.Client
	session    string
	closed     bool
	registry   *protocol.Registry
	heartbeat  time.Duration
}

func NewService(registry *protocol.Registry) *Service {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Service{state: State{Phase: "disconnected", Protocols: []string{}}, registry: registry, heartbeat: control.HeartbeatInterval}
}
func (s *Service) Status() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := s.state
	state.Protocols = append([]string{}, state.Protocols...)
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
func (s *Service) Connect(value string) State {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return State{Phase: "error", Message: "Application is shutting down", Protocols: []string{}}
	}
	s.generation++
	generation := s.generation
	if s.cancel != nil {
		s.cancel()
	}
	oldClient, oldSession := s.client, s.session
	s.client = nil
	s.session = ""
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.state = State{Phase: "connecting", Protocols: []string{}}
	s.mu.Unlock()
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
		s.state = State{Phase: "error", Message: err.Error(), Protocols: []string{}}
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
	message := "No VPN protocol configured"
	if len(available) > 0 {
		message = "Control connection only; VPN protocol is not active"
	}
	s.client = client
	s.session = session.ID
	s.state = State{Phase: "connected", Endpoint: profile.Endpoint, ServerName: session.Server.Name, Message: message, Protocols: available}
	s.mu.Unlock()
	go s.monitor(ctx, generation, client, session.ID)
	return s.Status()
}
func (s *Service) monitor(ctx context.Context, generation uint64, client *control.Client, id string) {
	ticker := time.NewTicker(s.heartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := client.Refresh(ctx, id); err != nil {
				s.mu.Lock()
				if generation == s.generation {
					s.generation++
					if s.cancel != nil {
						s.cancel()
					}
					s.cancel = nil
					s.client = nil
					s.session = ""
					s.state.Phase = "error"
					s.state.Message = err.Error()
					s.state.Traffic = protocol.Stats{}
				}
				s.mu.Unlock()
				client.Close()
				return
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
	client, id := s.client, s.session
	s.client = nil
	s.session = ""
	s.state = State{Phase: "disconnected", Protocols: []string{}}
	s.mu.Unlock()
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

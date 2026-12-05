// Package desktop exposes the control and raw packet transports to the Wails UI.
package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/clientconfig"
	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/netroute"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

type State struct {
	Phase      string         `json:"phase"`
	Routing    string         `json:"routing"`
	Tunnel     string         `json:"tunnel"`
	Endpoint   string         `json:"endpoint"`
	ServerName string         `json:"serverName"`
	Message    string         `json:"message"`
	Protocols  []string       `json:"protocols"`
	Traffic    protocol.Stats `json:"traffic"`
}

func disconnectedState() State {
	return State{Phase: "disconnected", Tunnel: "inactive", Routing: "inactive", Protocols: []string{}}
}

type routingDevice interface {
	Close() error
	Done() <-chan struct{}
	Err() error
}

type Service struct {
	configs        clientconfig.Store
	mu             sync.Mutex
	state          State
	generation     uint64
	cancel         context.CancelFunc
	client         *control.Client
	session        string
	device         routingDevice
	activate       func(context.Context, netroute.Request, morphweft.PacketSession) (routingDevice, error)
	transport      protocol.Session
	activeProtocol string
	closed         bool
	registry       *protocol.Registry
	heartbeat      time.Duration
}

func (s *Service) Configs() (clientconfig.Collection, error) { return s.configs.List() }
func (s *Service) SaveConfig(name, value string) (clientconfig.Collection, error) {
	return s.configs.Save(name, "", value)
}
func (s *Service) DetectConfig(id string) (clientconfig.Collection, error) {
	return s.configs.Detect(id)
}
func (s *Service) SelectConfig(id string) (clientconfig.Collection, error) {
	return s.configs.Select(id)
}
func (s *Service) DeleteConfig(id string) (clientconfig.Collection, error) {
	return s.configs.Delete(id)
}

func NewService(registry *protocol.Registry) *Service {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Service{configs: clientconfig.Store{Locate: clientconfig.DetectCountry}, state: disconnectedState(), registry: registry, heartbeat: control.HeartbeatInterval, activate: func(ctx context.Context, r netroute.Request, p morphweft.PacketSession) (routingDevice, error) {
		return netroute.Activate(ctx, r, p)
	}}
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
		return State{Phase: "error", Tunnel: "inactive", Routing: "inactive", Message: "Application is shutting down", Protocols: []string{}}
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
	oldDevice := s.device
	s.device = nil
	ctx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.state = disconnectedState()
	s.state.Phase = "connecting"
	s.mu.Unlock()
	if oldDevice != nil {
		oldDevice.Close()
	}
	closeTransport(oldTransport)
	cleanup(oldClient, oldSession)
	profile, err := connection.Parse(value)
	var client *control.Client
	var session control.SessionInfo
	var controlIP string
	if err == nil {
		var pinned string
		pinned, controlIP, err = netroute.ResolveEndpoint(ctx, profile.Endpoint)
		if err == nil {
			pinnedProfile := profile
			pinnedProfile.Endpoint = pinned
			client, err = control.NewClient(pinnedProfile)
		}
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
	s.state = State{Phase: "connected", Tunnel: "inactive", Routing: "inactive", Endpoint: profile.Endpoint, ServerName: session.Server.Name, Message: "No VPN protocol configured", Protocols: available}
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
		config, configErr := client.NewTunnelConfig(ctx, session.ID, protocolID)
		var initial morphweft.Grant
		var udpEndpoint, udpIP string
		if configErr == nil && protocolID == morphweft.ID {
			configErr = json.Unmarshal(config, &initial)
			if configErr == nil {
				udpEndpoint, udpIP, configErr = netroute.ResolveEndpoint(ctx, initial.Endpoint)
			}
			if configErr == nil {
				config, configErr = pinGrantEndpoint(config, udpEndpoint)
			}
		}
		if renewable, ok := driver.(protocol.ConfigRenewingClient); ok {
			renewable.SetConfigRenewer(func(ctx context.Context) (json.RawMessage, error) {
				b, e := client.NewTunnelConfig(ctx, session.ID, protocolID)
				if e != nil || protocolID != morphweft.ID {
					return b, e
				}
				var g morphweft.Grant
				if json.Unmarshal(b, &g) != nil || g.Endpoint != initial.Endpoint || g.IPv4 != initial.IPv4 || g.IPv6 != initial.IPv6 {
					return nil, errors.New("server changed tunnel lease; reconnect required")
				}
				return pinGrantEndpoint(b, udpEndpoint)
			})
		}
		if configErr == nil {
			transport, configErr = driver.Connect(ctx, config)
		}
		var device routingDevice
		var routingErr error
		if configErr == nil && session.Server.VPNAvailable && protocolID == morphweft.ID {
			s.mu.Lock()
			if generation == s.generation {
				s.state.Routing = "connecting"
				s.state.Message = "Configuring device routing and DNS…"
			}
			s.mu.Unlock()
			ips := []string{controlIP}
			if udpIP != controlIP {
				ips = append(ips, udpIP)
			}
			device, routingErr = s.activate(ctx, netroute.Request{IPv4: initial.IPv4, IPv6: initial.IPv6, Endpoints: ips}, transport.(morphweft.PacketSession))
		}
		s.mu.Lock()
		if generation != s.generation || s.closed {
			s.mu.Unlock()
			if device != nil {
				device.Close()
			}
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
			if routingErr != nil {
				s.state.Routing = "error"
				s.state.Message = routingErr.Error()
			} else if device != nil {
				s.device = device
				s.state.Routing = "active"
				s.state.Message = "Device routing active · IPv6 blocked"
				go s.monitorDevice(ctx, generation, device)
			}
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
			device := s.device
			if generation != s.generation {
				device = nil
			} else {
				s.device = nil
				s.state.Routing = "inactive"
			}
			s.mu.Unlock()
			if device != nil {
				device.Close()
			}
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
					s.state.Routing = "inactive"
					if s.device != nil {
						s.device.Close()
						s.device = nil
					}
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
	device := s.device
	s.device = nil
	s.client = nil
	s.session = ""
	s.transport = nil
	s.activeProtocol = ""
	s.state = disconnectedState()
	s.mu.Unlock()
	if device != nil {
		device.Close()
	}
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

func (s *Service) monitorDevice(ctx context.Context, generation uint64, d routingDevice) {
	select {
	case <-ctx.Done():
		return
	case <-d.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if generation == s.generation && s.device == d {
		s.device = nil
		s.state.Routing = "error"
		s.state.Message = "Device routing stopped; reconnect after checking the uplink and helper"
	}
}

// Preserve all received fields when pinning a dial target so MorphWeft's strict
// decoder still rejects unknown or malformed protocol fields.
func pinGrantEndpoint(config json.RawMessage, endpoint string) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(config, &fields) != nil || fields == nil {
		return nil, control.ErrResponse
	}
	fields["endpoint"], _ = json.Marshal(endpoint)
	return json.Marshal(fields)
}

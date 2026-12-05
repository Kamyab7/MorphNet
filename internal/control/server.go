// Package control implements the authenticated MorphNet control plane, not a VPN.
package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"github.com/Kamyab7/MorphNet/internal/serverstate"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Kamyab7/MorphNet/internal/protocol"
)

const SessionTTL = 60 * time.Second
const HeartbeatInterval = 10 * time.Second
const maxSessions = 1024

type ServerInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Protocols    []string `json:"protocols"`
	VPNAvailable bool     `json:"vpnAvailable"`
}
type SessionInfo struct {
	ID             string         `json:"id"`
	Server         ServerInfo     `json:"server"`
	ExpiresAt      time.Time      `json:"expiresAt"`
	Traffic        protocol.Stats `json:"traffic"`
	RenewProtocols []string       `json:"renewProtocols,omitempty"`
}

// Server tracks expiring control sessions. Registered protocol IDs describe
// available code; registration alone never starts a VPN or reports protection.
type Server struct {
	state           *serverstate.Store
	owners          map[string]string
	started         map[string]time.Time
	identity        *Identity
	registry        *protocol.Registry
	mu              sync.Mutex
	sessions        map[string]time.Time
	providers       map[string]protocol.Session
	routing         atomic.Bool
	lastAuthFailure atomic.Int64
	now             func() time.Time
}

func NewServer(identity *Identity, registry *protocol.Registry) *Server {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Server{owners: map[string]string{}, started: map[string]time.Time{}, identity: identity, registry: registry, sessions: make(map[string]time.Time), providers: make(map[string]protocol.Session), now: time.Now}
}
func (s *Server) info() ServerInfo {
	name := s.identity.Name
	if s.state != nil {
		if v, e := s.state.Settings(); e == nil {
			name = v.Name
		}
	}
	return ServerInfo{ID: s.identity.ID, Name: name, Protocols: s.registry.IDs(), VPNAvailable: s.routing.Load()}
}

// SetRoutingAvailable reports OS adapter readiness, not a cryptographic security guarantee.
func (s *Server) SetRoutingAvailable(active bool) { s.routing.Store(active) }
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func failure(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/info", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, http.StatusOK, s.info()) })
	mux.HandleFunc("POST /v1/sessions", s.create)
	mux.HandleFunc("GET /v1/sessions/{id}", s.refresh)
	mux.HandleFunc("DELETE /v1/sessions/{id}", s.remove)
	mux.HandleFunc("POST /v1/sessions/{id}/tunnels", s.newTunnel)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		if s.state != nil {
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			owner, valid := s.state.Authenticate(token)
			if !ok || !valid {
				now := time.Now().Unix()
				last := s.lastAuthFailure.Load()
				if now-last >= 5 && s.lastAuthFailure.CompareAndSwap(last, now) {
					_ = s.state.Event("authentication", "VPN credential authentication failed", "")
				}
				failure(w, http.StatusUnauthorized, "authentication failed")
				return
			}
			r = r.WithContext(context.WithValue(r.Context(), ownerKey{}, owner))
		} else {
			expected := sha256.Sum256([]byte("Bearer " + s.identity.Token))
			supplied := sha256.Sum256([]byte(r.Header.Get("Authorization")))
			if subtle.ConstantTimeCompare(expected[:], supplied[:]) != 1 {
				failure(w, http.StatusUnauthorized, "authentication failed")
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Server) pruneLocked(now time.Time) {
	for id, expiry := range s.sessions {
		if !now.Before(expiry) || (s.state != nil && !s.state.Allowed(s.owners[id])) {
			s.revokeLocked(id)
			delete(s.sessions, id)
		}
	}
}
func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil || len(body) != 0 {
		failure(w, http.StatusBadRequest, "session request must have an empty body")
		return
	}
	id, err := randomHex(16)
	if err != nil {
		failure(w, http.StatusInternalServerError, "cannot create session")
		return
	}
	s.mu.Lock()
	now := s.now()
	s.pruneLocked(now)
	if len(s.sessions) >= maxSessions {
		s.mu.Unlock()
		failure(w, http.StatusServiceUnavailable, "session limit reached")
		return
	}
	expires := now.Add(SessionTTL)
	s.sessions[id] = expires
	if s.state != nil {
		owner, _ := r.Context().Value(ownerKey{}).(string)
		if !s.requestAllowed(r, owner) {
			delete(s.sessions, id)
			s.mu.Unlock()
			failure(w, http.StatusUnauthorized, "authentication failed")
			return
		}
		s.owners[id] = owner
		s.started[id] = now
		if e := s.state.OpenSession(id, owner, now); e != nil {
			delete(s.sessions, id)
			delete(s.owners, id)
			delete(s.started, id)
			s.mu.Unlock()
			failure(w, 503, "cannot persist session")
			return
		}
		_ = s.state.Event("connection", "Control session opened", owner)
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, SessionInfo{ID: id, Server: s.info(), ExpiresAt: expires})
}
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	now := s.now()
	s.pruneLocked(now)
	id := r.PathValue("id")
	if !s.ownsLocked(r, id) {
		s.mu.Unlock()
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	if _, ok := s.sessions[id]; !ok {
		s.mu.Unlock()
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	expires := now.Add(SessionTTL)
	s.sessions[id] = expires
	renew := []string{}
	for name, provider := range s.providers {
		if p, ok := provider.(protocol.RenewalProvider); ok && p.NeedsRenewal(id) {
			renew = append(renew, name)
		}
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, SessionInfo{ID: id, Server: s.info(), ExpiresAt: expires, RenewProtocols: renew})
}
func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.pruneLocked(s.now())
	id := r.PathValue("id")
	if !s.ownsLocked(r, id) {
		s.mu.Unlock()
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	_, ok := s.sessions[id]
	s.revokeLocked(id)
	delete(s.sessions, id)
	s.mu.Unlock()
	if !ok {
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// Serve takes ownership of listener, serves TLS, and drains requests on cancellation.
func (s *Server) Serve(ctx context.Context, listener net.Listener) error {
	cert, err := s.identity.certificate()
	if err != nil {
		listener.Close()
		return errors.New("invalid server certificate")
	}
	server := &http.Server{Handler: s.Handler(), TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert}}, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 8192}
	done := make(chan struct{})
	shutdownDone := make(chan struct{})
	go func() {
		defer close(shutdownDone)
		ticker := time.NewTicker(HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				s.mu.Lock()
				s.pruneLocked(s.now())
				s.mu.Unlock()
			case <-ctx.Done():
				timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				if server.Shutdown(timeout) != nil {
					_ = server.Close()
				}
				return
			}
		}
	}()
	err = server.ServeTLS(listener, "", "")
	close(done)
	<-shutdownDone
	s.mu.Lock()
	for id := range s.sessions {
		s.revokeLocked(id)
	}
	clear(s.sessions)
	providers := make([]protocol.Session, 0, len(s.providers))
	for _, provider := range s.providers {
		providers = append(providers, provider)
	}
	s.mu.Unlock()
	for _, provider := range providers {
		_ = provider.Close()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// AttachProtocol installs a running provisioner. The control server owns its
// lifecycle after attachment and closes it when Serve terminates.
func (s *Server) AttachProtocol(id string, session protocol.Session) error {
	if _, ok := s.registry.Lookup(id); !ok {
		return errors.New("protocol is not registered")
	}
	if _, ok := session.(protocol.Provisioner); !ok {
		return errors.New("protocol does not support provisioning")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.providers[id]; exists {
		return errors.New("protocol already attached")
	}
	s.providers[id] = session
	return nil
}
func (s *Server) revokeLocked(id string) {
	if s.state != nil {
		if _, ok := s.owners[id]; ok {
			v := s.snapshotLocked(id)
			now := s.now()
			v.EndedAt = &now
			v.Ready = false
			_ = s.state.RecordSession(v)
			_ = s.state.Event("connection", "Control session closed", v.DeviceID)
			delete(s.owners, id)
			delete(s.started, id)
		}
	}

	for _, session := range s.providers {
		_ = session.(protocol.Provisioner).RevokeClient(id)
	}
}
func (s *Server) newTunnel(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Protocol string `json:"protocol"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&request) != nil {
		failure(w, http.StatusBadRequest, "invalid tunnel request")
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF || request.Protocol == "" {
		failure(w, http.StatusBadRequest, "invalid tunnel request")
		return
	}
	id := r.PathValue("id")
	s.mu.Lock()
	s.pruneLocked(s.now())
	if !s.ownsLocked(r, id) {
		s.mu.Unlock()
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	_, exists := s.sessions[id]
	provider := s.providers[request.Protocol]
	s.mu.Unlock()
	if !exists {
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	if provider == nil {
		failure(w, http.StatusServiceUnavailable, "tunnel protocol unavailable")
		return
	}
	config, err := provider.(protocol.Provisioner).NewClientConfig(r.Context(), id)
	if err != nil || len(config) > 16384 || !json.Valid(config) {
		failure(w, http.StatusServiceUnavailable, "cannot provision tunnel")
		return
	}
	s.mu.Lock()
	s.pruneLocked(s.now())
	_, exists = s.sessions[id]
	if s.state != nil && !s.state.Allowed(s.owners[id]) {
		exists = false
	}
	if !exists {
		_ = provider.(protocol.Provisioner).RevokeClient(id)
	}
	s.mu.Unlock()
	if !exists {
		failure(w, http.StatusNotFound, "session not found")
		return
	}
	writeJSON(w, http.StatusCreated, config)
}

type ownerKey struct{}

func (s *Server) SetState(state *serverstate.Store) { s.state = state }
func (s *Server) ownsLocked(r *http.Request, id string) bool {
	if s.state == nil {
		return true
	}
	owner, _ := r.Context().Value(ownerKey{}).(string)
	return owner != "" && s.owners[id] == owner && s.requestAllowed(r, owner)
}
func (s *Server) snapshotLocked(id string) serverstate.Connection {
	c := serverstate.Connection{ID: id, DeviceID: s.owners[id], StartedAt: s.started[id], LastSeen: s.sessions[id].Add(-SessionTTL)}
	for _, p := range s.providers {
		if reporter, ok := p.(protocol.PeerReporter); ok {
			v := reporter.PeerStats(id)
			c.IPv4 = v.IPv4
			c.IPv6 = v.IPv6
			c.Ready = v.Ready
			if v.LastSeen.After(c.LastSeen) {
				c.LastSeen = v.LastSeen
			}
			c.Upload += v.UploadedBytes
			c.Download += v.DownloadedBytes
		}
	}
	return c
}
func (s *Server) Snapshot() []serverstate.Connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.now())
	v := []serverstate.Connection{}
	for id := range s.sessions {
		v = append(v, s.snapshotLocked(id))
	}
	return v
}
func (s *Server) Disconnect(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.sessions[id]; !ok {
		return false
	}
	s.revokeLocked(id)
	delete(s.sessions, id)
	return true
}
func (s *Server) RevokeDevice(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for session, owner := range s.owners {
		if owner == id {
			s.revokeLocked(session)
			delete(s.sessions, session)
		}
	}
}
func (s *Server) RoutingAvailable() bool { return s.routing.Load() }

func (s *Server) requestAllowed(r *http.Request, owner string) bool {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	id, valid := s.state.Authenticate(token)
	return ok && valid && id == owner
}

func (s *Server) TransportAvailable() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.providers) == 0 {
		return false
	}
	for _, p := range s.providers {
		if monitored, ok := p.(protocol.MonitoredSession); ok {
			select {
			case <-monitored.Done():
				return false
			default:
			}
		}
	}
	return true
}

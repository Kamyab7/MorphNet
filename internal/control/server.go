// Package control implements the authenticated MorphNet control plane, not a VPN.
package control

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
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
	identity  *Identity
	registry  *protocol.Registry
	mu        sync.Mutex
	sessions  map[string]time.Time
	providers map[string]protocol.Session
	routing   atomic.Bool
	now       func() time.Time
}

func NewServer(identity *Identity, registry *protocol.Registry) *Server {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Server{identity: identity, registry: registry, sessions: make(map[string]time.Time), providers: make(map[string]protocol.Session), now: time.Now}
}
func (s *Server) info() ServerInfo {
	return ServerInfo{ID: s.identity.ID, Name: s.identity.Name, Protocols: s.registry.IDs(), VPNAvailable: s.routing.Load()}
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
		expected := sha256.Sum256([]byte("Bearer " + s.identity.Token))
		supplied := sha256.Sum256([]byte(r.Header.Get("Authorization")))
		if subtle.ConstantTimeCompare(expected[:], supplied[:]) != 1 {
			failure(w, http.StatusUnauthorized, "authentication failed")
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func (s *Server) pruneLocked(now time.Time) {
	for id, expiry := range s.sessions {
		if !now.Before(expiry) {
			delete(s.sessions, id)
			s.revokeLocked(id)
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
	s.mu.Unlock()
	writeJSON(w, http.StatusCreated, SessionInfo{ID: id, Server: s.info(), ExpiresAt: expires})
}
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	now := s.now()
	s.pruneLocked(now)
	id := r.PathValue("id")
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
	_, ok := s.sessions[id]
	delete(s.sessions, id)
	s.revokeLocked(id)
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

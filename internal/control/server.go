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
	ID        string         `json:"id"`
	Server    ServerInfo     `json:"server"`
	ExpiresAt time.Time      `json:"expiresAt"`
	Traffic   protocol.Stats `json:"traffic"`
}

// Server tracks expiring control sessions. Registered protocol IDs describe
// available code; registration alone never starts a VPN or reports protection.
type Server struct {
	identity *Identity
	registry *protocol.Registry
	mu       sync.Mutex
	sessions map[string]time.Time
	now      func() time.Time
}

func NewServer(identity *Identity, registry *protocol.Registry) *Server {
	if registry == nil {
		registry = &protocol.Registry{}
	}
	return &Server{identity: identity, registry: registry, sessions: make(map[string]time.Time), now: time.Now}
}
func (s *Server) info() ServerInfo {
	return ServerInfo{ID: s.identity.ID, Name: s.identity.Name, Protocols: s.registry.IDs(), VPNAvailable: false}
}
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
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, SessionInfo{ID: id, Server: s.info(), ExpiresAt: expires})
}
func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.pruneLocked(s.now())
	id := r.PathValue("id")
	_, ok := s.sessions[id]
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
	clear(s.sessions)
	s.mu.Unlock()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

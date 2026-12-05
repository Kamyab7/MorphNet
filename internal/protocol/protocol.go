// Package protocol defines the extension boundary for custom VPN implementations.
// No transport, routing policy, or operating-system networking is provided here.
package protocol

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"sync"
	"time"
)

// Stats counts tunnel payload bytes, not control-plane traffic.
type Stats struct {
	UploadedBytes   uint64 `json:"uploadedBytes"`
	DownloadedBytes uint64 `json:"downloadedBytes"`
}

// Session must support concurrent Stats and idempotent Close calls. Implementations
// must release their networking resources when the startup context is cancelled.
type Session interface {
	Close() error
	Stats() Stats
}

// Client and Server own validation of their opaque configuration and all tunnel,
// routing, encryption, and privilege handling. The context owns the session lifetime.
type Client interface {
	Connect(context.Context, json.RawMessage) (Session, error)
}
type Server interface {
	Start(context.Context, json.RawMessage) (Session, error)
}

// Factory creates independent implementations for each side of a protocol.
// An ID identifies a compatible wire version, for example "my-protocol-v1".
type Factory interface {
	ID() string
	NewClient() Client
	NewServer() Server
}

// Registry is safe for concurrent use. Its zero value is usable.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

var validID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

func (r *Registry) Register(factory Factory) error {
	if factory == nil || !validID.MatchString(factory.ID()) {
		return errors.New("invalid protocol factory or ID")
	}
	id := factory.ID()
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[id]; exists {
		return errors.New("protocol ID already registered")
	}
	if r.factories == nil {
		r.factories = make(map[string]Factory)
	}
	r.factories[id] = factory
	return nil
}
func (r *Registry) Lookup(id string) (Factory, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	factory, ok := r.factories[id]
	return factory, ok
}
func (r *Registry) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.factories))
	for id := range r.factories {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// Provisioner is optionally implemented by a running server session. Client
// configuration is a private credential and must only be returned over the
// authenticated control channel. Revocation must also discard pending grants.
type Provisioner interface {
	NewClientConfig(context.Context, string) (json.RawMessage, error)
	RevokeClient(string) error
}

// MonitoredSession reports terminal transport failure separately from control
// connectivity. Err is nil on normal closure; Done closes exactly once.
type MonitoredSession interface {
	Session
	Done() <-chan struct{}
	Err() error
}

// ConfigRenewingClient accepts a control-plane grant issuer before Connect.
// The callback must honor cancellation and return a fresh, private grant.
type ConfigRenewingClient interface {
	SetConfigRenewer(func(context.Context) (json.RawMessage, error))
}

// RenewalRequester lets a control heartbeat convey the server's record limit.
type RenewalRequester interface{ RequestRenewal() }
type RenewalProvider interface{ NeedsRenewal(string) bool }

// PeerStats is a snapshot of a control session's tunnel, with client-perspective counters.
type PeerStats struct {
	IPv4            string    `json:"ipv4"`
	IPv6            string    `json:"ipv6"`
	Ready           bool      `json:"ready"`
	LastSeen        time.Time `json:"lastSeen"`
	UploadedBytes   uint64    `json:"uploadedBytes"`
	DownloadedBytes uint64    `json:"downloadedBytes"`
}
type PeerReporter interface{ PeerStats(string) PeerStats }

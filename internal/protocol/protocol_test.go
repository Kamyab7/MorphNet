package protocol_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/Kamyab7/MorphNet/internal/protocol"
)

// fake is a test-only protocol, deliberately absent from production binaries.
type fake struct{ id string }

func (f fake) ID() string               { return f.id }
func (fake) NewClient() protocol.Client { return fakeEndpoint{} }
func (fake) NewServer() protocol.Server { return fakeEndpoint{} }

type fakeEndpoint struct{}

func (fakeEndpoint) Connect(ctx context.Context, config json.RawMessage) (protocol.Session, error) {
	return start(ctx, config)
}
func (fakeEndpoint) Start(ctx context.Context, config json.RawMessage) (protocol.Session, error) {
	return start(ctx, config)
}

type fakeSession struct {
	mu     sync.Mutex
	closed bool
}

func (s *fakeSession) Close() error { s.mu.Lock(); s.closed = true; s.mu.Unlock(); return nil }
func (s *fakeSession) Stats() protocol.Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return protocol.Stats{}
	}
	return protocol.Stats{UploadedBytes: 42, DownloadedBytes: 84}
}
func start(ctx context.Context, config json.RawMessage) (protocol.Session, error) {
	if !json.Valid(config) {
		return nil, context.Canceled
	}
	s := &fakeSession{}
	go func() { <-ctx.Done(); s.Close() }()
	return s, nil
}
func TestRegistryAndLifecycle(t *testing.T) {
	r := &protocol.Registry{}
	if len(r.IDs()) != 0 {
		t.Fatal("built-in protocol registered")
	}
	if r.Register(nil) == nil || r.Register(fake{id: "Bad ID"}) == nil {
		t.Fatal("invalid factory accepted")
	}
	if err := r.Register(fake{id: "test-v1"}); err != nil {
		t.Fatal(err)
	}
	if r.Register(fake{id: "test-v1"}) == nil {
		t.Fatal("duplicate accepted")
	}
	factory, ok := r.Lookup("test-v1")
	if !ok {
		t.Fatal("missing factory")
	}
	if _, ok = r.Lookup("unknown"); ok {
		t.Fatal("unexpected factory")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := factory.NewClient().Connect(ctx, json.RawMessage(`{"custom":"client"}`))
	if err != nil {
		t.Fatal(err)
	}
	server, err := factory.NewServer().Start(ctx, json.RawMessage(`{"custom":"server"}`))
	if err != nil {
		t.Fatal(err)
	}
	if client.Stats().UploadedBytes != 42 || server.Stats().DownloadedBytes != 84 {
		t.Fatal("missing protocol stats")
	}
	_ = client.Close()
	_ = client.Close()
	_ = server.Close()
	if client.Stats().UploadedBytes != 0 {
		t.Fatal("session not closed")
	}
	ids := r.IDs()
	ids[0] = "mutated"
	if r.IDs()[0] != "test-v1" {
		t.Fatal("mutable registry exposed")
	}
}
func TestConcurrentRegistry(t *testing.T) {
	r := &protocol.Registry{}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { _ = r.Register(fake{id: "test-v1"}); r.Lookup("test-v1"); r.IDs() })
	}
	wg.Wait()
	if len(r.IDs()) != 1 {
		t.Fatal("bad registration count")
	}
}

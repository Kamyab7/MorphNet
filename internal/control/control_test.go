package control

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/protocol"
)

func setup(t *testing.T) (*Server, *Client, connection.Profile, context.CancelFunc, <-chan error) {
	t.Helper()
	identity, err := LoadIdentity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	profile, err := identity.Profile(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(identity, &protocol.Registry{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	client, err := NewClient(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		client.Close()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(7 * time.Second):
			t.Error("shutdown timed out")
		}
	})
	return server, client, profile, cancel, done
}
func TestSessionLifecycleAndExpiry(t *testing.T) {
	server, client, _, _, _ := setup(t)
	ctx := context.Background()
	info, err := client.Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if info.VPNAvailable || info.Protocols == nil || len(info.Protocols) != 0 {
		t.Fatal("VPN capability incorrectly advertised")
	}
	session, err := client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if session.Traffic != (protocol.Stats{}) {
		t.Fatal("control session reported VPN traffic")
	}
	session, err = client.Refresh(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.Disconnect(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = client.Refresh(ctx, session.ID); !errors.Is(err, ErrSessionExpired) {
		t.Fatal("deleted session still present", err)
	}
	if err = client.Disconnect(ctx, session.ID); err != nil {
		t.Fatal("disconnect not idempotent", err)
	}
	session, err = client.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	server.now = func() time.Time { return time.Now().Add(SessionTTL + time.Second) }
	server.mu.Unlock()
	if _, err = client.Refresh(ctx, session.ID); !errors.Is(err, ErrSessionExpired) {
		t.Fatal("expired session refreshed", err)
	}
}
func TestAuthenticationPinningAndSanitizedErrors(t *testing.T) {
	_, client, profile, _, _ := setup(t)
	ctx := context.Background()
	bad := profile
	bad.Token = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("x", 32)))
	unauthorized, _ := NewClient(bad)
	defer unauthorized.Close()
	if _, err := unauthorized.Info(ctx); !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
	bad = profile
	bad.Fingerprint = strings.Repeat("00", 32)
	untrusted, _ := NewClient(bad)
	defer untrusted.Close()
	if _, err := untrusted.Info(ctx); !errors.Is(err, ErrCertificate) {
		t.Fatal(err)
	}
	request, _ := http.NewRequestWithContext(ctx, "GET", "https://"+profile.Endpoint+"/v1/info", nil)
	response, err := client.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != 401 {
		t.Fatal("missing bearer token accepted")
	}
	_, err = untrusted.Connect(ctx)
	if err == nil || strings.Contains(err.Error(), profile.Token) || strings.Contains(err.Error(), profile.Fingerprint) {
		t.Fatal("credentials exposed")
	}
}
func TestIdentityPersistsAndRejectsCorruption(t *testing.T) {
	directory := t.TempDir()
	a, err := LoadIdentity(directory)
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadIdentity(directory)
	if err != nil {
		t.Fatal(err)
	}
	if *a != *b {
		t.Fatal("identity changed on restart")
	}
	for path, mode := range map[string]os.FileMode{directory: 0700, filepath.Join(directory, "identity.json"): 0600} {
		info, err := os.Stat(path)
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != mode) {
			t.Fatal("incorrect credential permissions", err)
		}
	}
	path := filepath.Join(directory, "identity.json")
	if err = os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = LoadIdentity(directory); err == nil {
		t.Fatal("corrupt identity silently replaced")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "broken" {
		t.Fatal("corrupt identity changed")
	}
}
func TestIdentityConcurrentCreation(t *testing.T) {
	directory := t.TempDir()
	var wg sync.WaitGroup
	ids := make(chan string, 10)
	for range 10 {
		wg.Go(func() {
			i, err := LoadIdentity(directory)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- i.ID
		})
	}
	wg.Wait()
	close(ids)
	id := ""
	for value := range ids {
		if id != "" && value != id {
			t.Fatal("concurrent identity mismatch")
		}
		id = value
	}
}
func TestExpiredCertificate(t *testing.T) {
	identity, err := generateIdentity()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	template := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Now().Add(-2 * time.Hour), NotAfter: time.Now().Add(-time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	identity.CertificatePEM = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}))
	identity.PrivateKeyPEM = string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- NewServer(identity, nil).Serve(ctx, listener) }()
	defer func() { cancel(); <-done }()
	p, _ := identity.Profile(listener.Addr().String())
	client, _ := NewClient(p)
	defer client.Close()
	if _, err := client.Info(ctx); !errors.Is(err, ErrCertificate) {
		t.Fatal("expired pinned certificate accepted", err)
	}
}
func TestRedirectDoesNotLeakToken(t *testing.T) {
	var visited atomic.Bool
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { visited.Store(true) }))
	defer destination.Close()
	_, client, _, _, _ := setup(t)
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, destination.URL, 307) }))
	defer source.Close()
	client.profile.Endpoint = strings.TrimPrefix(source.URL, "https://")
	transport := client.http.Transport.(*http.Transport)
	pin := fingerprint(source.Certificate().Raw)
	profile := client.profile
	profile.Fingerprint = pin
	redirectClient, _ := NewClient(profile)
	defer redirectClient.Close()
	transport.CloseIdleConnections()
	if _, err := redirectClient.Info(context.Background()); !errors.Is(err, ErrResponse) {
		t.Fatal("redirect accepted", err)
	}
	if visited.Load() {
		t.Fatal("redirect followed")
	}
}
func TestConcurrentSessionsAndShutdown(t *testing.T) {
	server, client, _, cancel, _ := setup(t)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			session, err := client.Connect(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			if _, err = client.Refresh(context.Background(), session.ID); err != nil {
				t.Error(err)
			}
			if err = client.Disconnect(context.Background(), session.ID); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	server.mu.Lock()
	remaining := len(server.sessions)
	server.mu.Unlock()
	if remaining != 0 {
		t.Fatal("sessions leaked")
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for {
		_, err := client.Info(context.Background())
		if err != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("server still accepting requests")
		}
	}
}
func TestSessionLimitAndRequestBody(t *testing.T) {
	server, client, p, _, _ := setup(t)
	request, _ := http.NewRequest("POST", "https://"+p.Endpoint+"/v1/sessions", strings.NewReader("not expected"))
	request.Header.Set("Authorization", "Bearer "+p.Token)
	response, err := client.http.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != 400 {
		t.Fatal("unexpected body accepted")
	}
	server.mu.Lock()
	for n := range maxSessions {
		server.sessions[big.NewInt(int64(n)).String()] = time.Now().Add(time.Minute)
	}
	server.mu.Unlock()
	if _, err := client.Connect(context.Background()); !errors.Is(err, ErrResponse) {
		t.Fatal("session limit not enforced", err)
	}
}
func TestResponseSizeAndInvalidSessionID(t *testing.T) {
	_, client, _, _, _ := setup(t)
	if _, err := client.Refresh(context.Background(), "../info"); !errors.Is(err, ErrResponse) {
		t.Fatal("invalid path allowed")
	}
	if err := client.Disconnect(context.Background(), "../info"); !errors.Is(err, ErrResponse) {
		t.Fatal("invalid path allowed")
	}
	source := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"name": strings.Repeat("x", 17000)})
	}))
	defer source.Close()
	p := client.profile
	p.Endpoint = strings.TrimPrefix(source.URL, "https://")
	p.Fingerprint = fingerprint(source.Certificate().Raw)
	oversized, _ := NewClient(p)
	defer oversized.Close()
	if _, err := oversized.Info(context.Background()); !errors.Is(err, ErrResponse) {
		t.Fatal("oversized response accepted", err)
	}
}

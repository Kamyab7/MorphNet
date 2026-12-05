package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/Kamyab7/MorphNet/internal/connection"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/serverstate"
)

func setup(t *testing.T) (*Dashboard, *httptest.Server, *http.Client, string) {
	t.Helper()
	directory := t.TempDir()
	state, e := serverstate.Open(directory)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { state.Close() })
	if e = state.Bootstrap(); e != nil {
		t.Fatal(e)
	}
	identity, e := control.LoadIdentity(directory)
	if e != nil {
		t.Fatal(e)
	}
	state.Seed(identity.Token, serverstate.Settings{Name: "Test", Network: serverstate.Network{Listen: "127.0.0.1:18443", Advertise: "127.0.0.1:18443", UDPListen: "127.0.0.1:18443", UDPAdvertise: "127.0.0.1:18443", DashboardListen: "127.0.0.1:18444"}})
	profile, _ := identity.Profile("127.0.0.1:18443")
	c := control.NewServer(identity, nil)
	c.SetState(state)
	d := New(state, c, profile, "test", nil)
	server := httptest.NewTLSServer(d.Handler())
	t.Cleanup(server.Close)
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	b, _ := os.ReadFile(filepath.Join(directory, "admin-bootstrap.txt"))
	password := strings.TrimSpace(strings.Split(string(b), "Password: ")[1])
	return d, server, client, password
}
func request(t *testing.T, client *http.Client, base, path, method, csrf string, body any) (int, []byte) {
	t.Helper()
	var input io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		input = bytes.NewReader(b)
	}
	r, _ := http.NewRequest(method, base+"/admin/api/v1/"+path, input)
	r.Header.Set("Content-Type", "application/json")
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	response, e := client.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	data, e := io.ReadAll(response.Body)
	if e != nil {
		t.Fatal(e)
	}
	return response.StatusCode, data
}
func login(t *testing.T, c *http.Client, url, password string) string {
	status, b := request(t, c, url, "login", "POST", "", map[string]string{"username": "admin", "password": password})
	if status != 200 {
		t.Fatalf("login %d %s", status, b)
	}
	var v map[string]string
	json.Unmarshal(b, &v)
	return v["csrf"]
}
func TestAuthenticationCSRFPasswordAndExpiry(t *testing.T) {
	d, s, c, p := setup(t)
	status, _ := request(t, c, s.URL, "overview", "GET", "", nil)
	if status != 401 {
		t.Fatal(status)
	}
	csrf := login(t, c, s.URL, p)
	status, _ = request(t, c, s.URL, "devices", "POST", "", map[string]string{"name": "laptop"})
	if status != 403 {
		t.Fatal("missing CSRF accepted")
	}
	status, b := request(t, c, s.URL, "devices", "POST", csrf, map[string]string{"name": "laptop"})
	if status != 201 || !bytes.Contains(b, []byte("morphnet://v1/")) || !bytes.Contains(b, []byte("data:image/png;base64,")) {
		t.Fatal(status, string(b))
	}
	status, _ = request(t, c, s.URL, "password", "POST", csrf, map[string]string{"current": "wrong", "password": "a-new-secure-password"})
	if status != 400 {
		t.Fatal(status)
	}
	status, _ = request(t, c, s.URL, "password", "POST", csrf, map[string]string{"current": p, "password": "a-new-secure-password"})
	if status != 200 {
		t.Fatal(status)
	}
	status, _ = request(t, c, s.URL, "overview", "GET", "", nil)
	if status != 401 {
		t.Fatal("old session survived password reset")
	}
	login(t, c, s.URL, "a-new-secure-password")
	d.Store.DB.Model(&serverstate.AdminSession{}).Where("1=1").Update("last_seen", time.Now().Add(-31*time.Minute))
	status, _ = request(t, c, s.URL, "overview", "GET", "", nil)
	if status != 401 {
		t.Fatal("idle session survived")
	}
	login(t, c, s.URL, "a-new-secure-password")
	d.Store.DB.Model(&serverstate.AdminSession{}).Where("1=1").Update("created_at", time.Now().Add(-25*time.Hour))
	status, _ = request(t, c, s.URL, "overview", "GET", "", nil)
	if status != 401 {
		t.Fatal("absolute session survived")
	}
}
func TestLoginThrottleAndOrigin(t *testing.T) {
	_, s, c, p := setup(t)
	for i := 0; i < 10; i++ {
		status, _ := request(t, c, s.URL, "login", "POST", "", map[string]string{"username": "admin", "password": "wrong"})
		if status != 401 {
			t.Fatal(status)
		}
	}
	status, _ := request(t, c, s.URL, "login", "POST", "", map[string]string{"username": "admin", "password": p})
	if status != 429 {
		t.Fatal("not throttled", status)
	}
	r, _ := http.NewRequest("POST", s.URL+"/admin/api/v1/login", strings.NewReader(`{}`))
	r.Header.Set("Origin", "https://attacker.example")
	response, e := c.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer response.Body.Close()
	if response.StatusCode != 403 {
		t.Fatal("cross origin accepted")
	}
}
func TestSettingsDiagnosticsAndCertificate(t *testing.T) {
	d, s, c, p := setup(t)
	csrf := login(t, c, s.URL, p)
	v, _ := d.Store.Settings()
	v.Network.Listen = "127.0.0.1:19443"
	v.Name = "Updated"
	status, b := request(t, c, s.URL, "settings", "PUT", csrf, v)
	if status != 200 {
		t.Fatal(status, string(b))
	}
	stored, _ := d.Store.Settings()
	if stored.Pending == nil || stored.Network.Listen == v.Network.Listen {
		t.Fatal("network settings applied without restart")
	}
	status, b = request(t, c, s.URL, "diagnostics", "GET", "", nil)
	if status != 200 || bytes.Contains(b, []byte(p)) || bytes.Contains(b, []byte(d.Profile.Token)) || bytes.Contains(b, []byte("passwordHash")) {
		t.Fatal("diagnostics secrets", status)
	}
	v.Network.Listen = "127.0.0.1:1"
	status, _ = request(t, c, s.URL, "settings", "PUT", csrf, v)
	if status != 400 {
		t.Fatal("invalid port accepted")
	}
	status, _ = request(t, c, s.URL, "settings/discard", "POST", csrf, nil)
	if status != 200 {
		t.Fatal(status)
	}
	cert, e := Certificate(d.Store.Directory, "192.0.2.1")
	if e != nil {
		t.Fatal(e)
	}
	cert2, e := Certificate(d.Store.Directory, "192.0.2.1")
	if e != nil || !bytes.Equal(cert.Certificate[0], cert2.Certificate[0]) {
		t.Fatal("dashboard cert not preserved")
	}
	cert3, e := Certificate(d.Store.Directory, "192.0.2.2")
	if e != nil || bytes.Equal(cert.Certificate[0], cert3.Certificate[0]) {
		t.Fatal("dashboard SAN not updated")
	}
}

func TestNamedCredentialRotationAndImmediateRevocation(t *testing.T) {
	d, s, c, password := setup(t)
	csrf := login(t, c, s.URL, password)
	listener, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Control.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if e := <-done; e != nil {
			t.Error(e)
		}
	})
	status, b := request(t, c, s.URL, "devices", "POST", csrf, map[string]string{"name": "Private laptop"})
	if status != 201 {
		t.Fatal(status, string(b))
	}
	var issued struct {
		Device           serverstate.Device `json:"device"`
		ConnectionString string             `json:"connectionString"`
	}
	if e = json.Unmarshal(b, &issued); e != nil {
		t.Fatal(e)
	}
	p, e := connection.Parse(issued.ConnectionString)
	if e != nil {
		t.Fatal(e)
	}
	p.Endpoint = listener.Addr().String()
	client, e := control.NewClient(p)
	if e != nil {
		t.Fatal(e)
	}
	defer client.Close()
	session, e := client.Connect(ctx)
	if e != nil {
		t.Fatal(e)
	}
	status, b = request(t, c, s.URL, "devices/"+issued.Device.ID+"/rotate", "POST", csrf, nil)
	if status != 201 {
		t.Fatal(status, string(b))
	}
	var rotated struct {
		ConnectionString string `json:"connectionString"`
	}
	json.Unmarshal(b, &rotated)
	if _, e = client.Refresh(ctx, session.ID); !errors.Is(e, control.ErrAuthentication) {
		t.Fatal("old credential survived rotation", e)
	}
	p, e = connection.Parse(rotated.ConnectionString)
	if e != nil {
		t.Fatal(e)
	}
	p.Endpoint = listener.Addr().String()
	next, e := control.NewClient(p)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if _, e = next.Connect(ctx); e != nil {
		t.Fatal(e)
	}
	status, _ = request(t, c, s.URL, "devices/"+issued.Device.ID+"/revoke", "POST", csrf, nil)
	if status != 200 {
		t.Fatal(status)
	}
	if len(d.Control.Snapshot()) != 0 {
		t.Fatal("revoked session still active")
	}
	if _, e = next.Connect(ctx); !errors.Is(e, control.ErrAuthentication) {
		t.Fatal("revoked credential reconnected", e)
	}
}

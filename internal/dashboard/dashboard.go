// Package dashboard serves the private browser management interface.
package dashboard

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"embed"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/serverstate"
	"github.com/skip2/go-qrcode"
)

//go:embed frontend/dist
var assets embed.FS

type attempt struct {
	Count int
	Since time.Time
}
type Dashboard struct {
	Store                    *serverstate.Store
	Control                  *control.Server
	Profile                  connection.Profile
	Version                  string
	Restart                  func()
	started                  time.Time
	mu                       sync.Mutex
	attempts                 map[string]attempt
	sampled                  time.Time
	collectionError          bool
	uploadRate, downloadRate float64
	previousUp, previousDown uint64
}

func New(s *serverstate.Store, c *control.Server, p connection.Profile, version string, restart func()) *Dashboard {
	return &Dashboard{Store: s, Control: c, Profile: p, Version: version, Restart: restart, started: time.Now(), attempts: map[string]attempt{}}
}
func jsonReply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter, status int, message string) {
	jsonReply(w, status, map[string]string{"error": message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		fail(w, 400, "Invalid request")
		return false
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		fail(w, 400, "Invalid request")
		return false
	}
	return true
}
func (d *Dashboard) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		sql, e := d.Store.DB.DB()
		if e != nil || sql.PingContext(r.Context()) != nil {
			fail(w, 503, "Dashboard database unavailable")
			return
		}
		jsonReply(w, 200, map[string]any{"ready": d.Control.TransportAvailable(), "routing": d.Control.RoutingAvailable()})
	})
	mux.HandleFunc("POST /admin/api/v1/login", d.login)
	mux.HandleFunc("GET /admin/api/v1/session", d.session)
	mux.HandleFunc("POST /admin/api/v1/logout", d.logout)
	mux.HandleFunc("POST /admin/api/v1/password", d.password)
	mux.HandleFunc("GET /admin/api/v1/overview", d.overview)
	mux.HandleFunc("GET /admin/api/v1/devices", d.devices)
	mux.HandleFunc("POST /admin/api/v1/devices", d.createDevice)
	mux.HandleFunc("POST /admin/api/v1/devices/{id}/revoke", d.revoke)
	mux.HandleFunc("POST /admin/api/v1/devices/{id}/rotate", d.rotate)
	mux.HandleFunc("POST /admin/api/v1/connections/{id}/disconnect", d.disconnect)
	mux.HandleFunc("GET /admin/api/v1/traffic", d.traffic)
	mux.HandleFunc("GET /admin/api/v1/events", d.events)
	mux.HandleFunc("GET /admin/api/v1/diagnostics", d.diagnostics)
	mux.HandleFunc("GET /admin/api/v1/settings", d.settings)
	mux.HandleFunc("PUT /admin/api/v1/settings", d.saveSettings)
	mux.HandleFunc("POST /admin/api/v1/settings/apply", d.apply)
	mux.HandleFunc("POST /admin/api/v1/settings/discard", d.discard)
	root, _ := fs.Sub(assets, "frontend/dist")
	files := http.FileServer(http.FS(root))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/admin/api/") {
			fail(w, 404, "Not found")
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			w.WriteHeader(405)
			return
		}
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, e := fs.Stat(root, path); e != nil {
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		if strings.HasPrefix(r.URL.Path, "/admin/api/") {
			if r.Method != "GET" && r.Method != "HEAD" {
				origin := r.Header.Get("Origin")
				if origin != "" {
					u, e := url.Parse(origin)
					if e != nil || u.Scheme != "https" || u.Host != r.Host {
						fail(w, 403, "Origin rejected")
						return
					}
				}
				if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
					fail(w, 403, "Origin rejected")
					return
				}
			}
			if r.URL.Path != "/admin/api/v1/login" {
				cookie, e := r.Cookie("morphnet_admin")
				if e != nil {
					fail(w, 401, "Please log in")
					return
				}
				var session serverstate.AdminSession
				if d.Store.DB.First(&session, "hash = ?", serverstate.Hash(cookie.Value)).Error != nil || time.Since(session.LastSeen) > 30*time.Minute || time.Since(session.CreatedAt) > 24*time.Hour {
					fail(w, 401, "Session expired. Please log in")
					return
				}
				if r.Method != "GET" && r.Method != "HEAD" && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-CSRF-Token")), []byte(session.CSRF)) != 1 {
					fail(w, 403, "Invalid session token")
					return
				}
				result := d.Store.DB.Model(&session).Update("last_seen", time.Now().UTC())
				if result.Error != nil || result.RowsAffected != 1 {
					fail(w, 503, "Session storage unavailable")
					return
				}
				r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, session))
			}
		}
		mux.ServeHTTP(w, r)
	})
}

type sessionKey struct{}

func (d *Dashboard) login(w http.ResponseWriter, r *http.Request) {
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	now := time.Now()
	d.mu.Lock()
	for key, v := range d.attempts {
		if now.Sub(v.Since) > 15*time.Minute {
			delete(d.attempts, key)
		}
	}
	a := d.attempts[host]
	if a.Since.IsZero() {
		a.Since = now
	}
	if a.Count >= 10 || len(d.attempts) >= 4096 && a.Count == 0 {
		d.mu.Unlock()
		w.Header().Set("Retry-After", "900")
		fail(w, 429, "Too many attempts. Try again in 15 minutes")
		return
	}
	a.Count++
	d.attempts[host] = a
	d.mu.Unlock()
	var v struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &v) {
		return
	}
	session, token, e := d.Store.Login(v.Username, v.Password)
	if e != nil {
		_ = d.Store.Event("authentication", "Administrator login failed", "")
		fail(w, 401, "Invalid username or password")
		return
	}
	d.mu.Lock()
	delete(d.attempts, host)
	d.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: "morphnet_admin", Value: token, Path: "/admin/api/", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 86400})
	_ = d.Store.Event("authentication", "Administrator logged in", "")
	jsonReply(w, 200, map[string]string{"csrf": session.CSRF, "username": "admin"})
}
func (d *Dashboard) session(w http.ResponseWriter, r *http.Request) {
	s := r.Context().Value(sessionKey{}).(serverstate.AdminSession)
	jsonReply(w, 200, map[string]string{"csrf": s.CSRF, "username": "admin"})
}
func (d *Dashboard) logout(w http.ResponseWriter, r *http.Request) {
	s := r.Context().Value(sessionKey{}).(serverstate.AdminSession)
	if d.Store.DB.Delete(&s).Error != nil {
		fail(w, 503, "Cannot end session")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: "morphnet_admin", Value: "", Path: "/admin/api/", MaxAge: -1, Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	jsonReply(w, 200, map[string]bool{"ok": true})
}
func (d *Dashboard) password(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Current  string `json:"current"`
		Password string `json:"password"`
	}
	if !decode(w, r, &v) {
		return
	}
	if e := d.Store.ChangePassword(v.Current, v.Password); e != nil {
		fail(w, 400, "Current password is incorrect, the new password is outside 12–72 bytes, or storage is unavailable")
		return
	}
	_ = d.Store.Event("admin", "Administrator password changed", "")
	jsonReply(w, 200, map[string]bool{"ok": true})
}
func (d *Dashboard) overview(w http.ResponseWriter, r *http.Request) {
	sessions := d.Control.Snapshot()
	active := 0
	for _, s := range sessions {
		if s.Ready {
			active++
		}
	}
	var totals struct {
		Upload   uint64
		Download uint64
	}
	if e := d.Store.DB.Model(&serverstate.Device{}).Select("COALESCE(SUM(upload),0) AS upload, COALESCE(SUM(download),0) AS download").Scan(&totals).Error; e != nil {
		fail(w, 503, "Traffic storage unavailable")
		return
	}
	settings, e := d.Store.Settings()
	if e != nil {
		fail(w, 503, "Settings unavailable")
		return
	}
	d.mu.Lock()
	sampled, collectionError, up, down := d.sampled, d.collectionError, d.uploadRate, d.downloadRate
	d.mu.Unlock()
	jsonReply(w, 200, map[string]any{"name": settings.Name, "version": d.Version, "uptime": int64(time.Since(d.started).Seconds()), "control": true, "transport": d.Control.TransportAvailable(), "routing": d.Control.RoutingAvailable(), "activeTunnels": active, "controlSessions": len(sessions), "upload": totals.Upload, "download": totals.Download, "uploadRate": up, "downloadRate": down, "sampledAt": sampled, "collectionError": collectionError})
}
func (d *Dashboard) devices(w http.ResponseWriter, r *http.Request) {
	devices, e := d.Store.Devices()
	if e != nil {
		fail(w, 503, "Device storage unavailable")
		return
	}
	var history []serverstate.Connection
	if e = d.Store.DB.Where("ended_at IS NOT NULL").Order("started_at DESC").Limit(100).Find(&history).Error; e != nil {
		fail(w, 503, "Connection history unavailable")
		return
	}
	jsonReply(w, 200, map[string]any{"devices": devices, "connections": d.Control.Snapshot(), "history": history})
}
func (d *Dashboard) credential(w http.ResponseWriter, device serverstate.Device, token string) {
	p := d.Profile
	v, e := d.Store.Settings()
	if e == nil && v.Network.Advertise != "" {
		p.Endpoint = v.Network.Advertise
	}
	p.Token = token
	encoded, e := connection.Encode(p)
	if e != nil {
		fail(w, 500, "Cannot encode connection credential")
		return
	}
	png, e := qrcode.Encode(encoded, qrcode.Medium, 384)
	if e != nil {
		fail(w, 500, "Cannot create QR code")
		return
	}
	jsonReply(w, 201, map[string]any{"device": device, "connectionString": encoded, "qr": "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)})
}
func (d *Dashboard) createDevice(w http.ResponseWriter, r *http.Request) {
	var v struct {
		Name      string     `json:"name"`
		ExpiresAt *time.Time `json:"expiresAt"`
	}
	if !decode(w, r, &v) {
		return
	}
	device, token, e := d.Store.NewDevice(v.Name, v.ExpiresAt)
	if e != nil {
		fail(w, 400, "Provide a name of 1–128 bytes and a future expiry")
		return
	}
	_ = d.Store.Event("access", "Device credential created", device.ID)
	d.credential(w, device, token)
}
func (d *Dashboard) revoke(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	result := d.Store.DB.Model(&serverstate.Device{}).Where("id = ?", id).Update("revoked", true)
	if result.Error != nil {
		fail(w, 503, "Cannot revoke credential")
		return
	}
	if result.RowsAffected == 0 {
		fail(w, 404, "Device not found")
		return
	}
	d.Control.RevokeDevice(id)
	_ = d.Store.Event("access", "Device credential revoked", id)
	jsonReply(w, 200, map[string]bool{"ok": true})
}
func (d *Dashboard) rotate(w http.ResponseWriter, r *http.Request) {
	var device serverstate.Device
	id := r.PathValue("id")
	if d.Store.DB.First(&device, "id = ?", id).Error != nil {
		fail(w, 404, "Device not found")
		return
	}
	if device.Legacy {
		fail(w, 400, "Create individual access before disabling legacy access")
		return
	}
	if device.ExpiresAt != nil && !device.ExpiresAt.After(time.Now()) {
		fail(w, 400, "Expired credentials cannot be rotated; create new access")
		return
	}
	token := serverstate.Secret()
	if d.Store.DB.Model(&device).Updates(map[string]any{"token_hash": serverstate.Hash(token), "revoked": false}).Error != nil {
		fail(w, 503, "Cannot rotate credential")
		return
	}
	d.Control.RevokeDevice(id)
	device.Revoked = false
	_ = d.Store.Event("access", "Device credential rotated", id)
	d.credential(w, device, token)
}
func (d *Dashboard) disconnect(w http.ResponseWriter, r *http.Request) {
	if !d.Control.Disconnect(r.PathValue("id")) {
		fail(w, 404, "Session not found")
		return
	}
	_ = d.Store.Event("admin", "Administrator disconnected a control session", "")
	jsonReply(w, 200, map[string]bool{"ok": true})
}
func (d *Dashboard) traffic(w http.ResponseWriter, r *http.Request) {
	period := r.URL.Query().Get("period")
	duration := 24 * time.Hour
	resolution := "minute"
	switch period {
	case "hour":
		duration = time.Hour
	case "day", "":
	case "week":
		duration = 7 * 24 * time.Hour
	case "month":
		duration = 30 * 24 * time.Hour
	default:
		fail(w, 400, "Invalid period")
		return
	}
	settings, e := d.Store.Settings()
	if e != nil {
		fail(w, 503, "Settings unavailable")
		return
	}
	if duration > time.Duration(settings.MinuteDays)*24*time.Hour {
		resolution = "day"
	}
	query := d.Store.DB.Model(&serverstate.Bucket{}).Where("resolution = ? AND at >= ?", resolution, time.Now().UTC().Add(-duration))
	if id := r.URL.Query().Get("deviceId"); id != "" {
		query = query.Where("device_id = ?", id)
	}
	var buckets []struct {
		At       time.Time `json:"at"`
		Upload   uint64    `json:"upload"`
		Download uint64    `json:"download"`
	}
	if e = query.Select("at, SUM(upload) AS upload, SUM(download) AS download").Group("at").Order("at").Scan(&buckets).Error; e != nil {
		fail(w, 503, "Traffic history unavailable")
		return
	}
	// Bound chart responses to about 60 points even for month-long histories.
	step := int64(duration.Seconds() / 60)
	grouped := map[int64]serverstate.Bucket{}
	for _, b := range buckets {
		key := b.At.Unix() / step * step
		v := grouped[key]
		v.At = time.Unix(key, 0).UTC()
		v.Upload += b.Upload
		v.Download += b.Download
		grouped[key] = v
	}
	chart := make([]serverstate.Bucket, 0, len(grouped))
	for _, b := range grouped {
		chart = append(chart, b)
	}
	sort.Slice(chart, func(i, j int) bool { return chart[i].At.Before(chart[j].At) })
	jsonReply(w, 200, map[string]any{"buckets": chart, "resolution": resolution})
}
func (d *Dashboard) events(w http.ResponseWriter, r *http.Request) {
	query := d.Store.DB.Order("id DESC").Limit(200)
	if kind := r.URL.Query().Get("kind"); kind != "" {
		query = query.Where("kind = ?", kind)
	}
	var events []serverstate.Event
	if query.Find(&events).Error != nil {
		fail(w, 503, "Events unavailable")
		return
	}
	jsonReply(w, 200, events)
}
func (d *Dashboard) diagnostics(w http.ResponseWriter, r *http.Request) {
	v, e := d.Store.Settings()
	if e != nil {
		fail(w, 503, "Settings unavailable")
		return
	}
	var events []serverstate.Event
	if d.Store.DB.Order("id DESC").Limit(200).Find(&events).Error != nil {
		fail(w, 503, "Events unavailable")
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="morphnet-diagnostics.json"`)
	jsonReply(w, 200, map[string]any{"version": d.Version, "generatedAt": time.Now().UTC(), "routing": d.Control.RoutingAvailable(), "network": v.Network, "events": events})
}
func (d *Dashboard) settings(w http.ResponseWriter, r *http.Request) {
	v, e := d.Store.Settings()
	if e != nil {
		fail(w, 503, "Settings unavailable")
		return
	}
	jsonReply(w, 200, v)
}
func (d *Dashboard) saveSettings(w http.ResponseWriter, r *http.Request) {
	var v serverstate.Settings
	if !decode(w, r, &v) {
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	if len(v.Name) < 1 || len(v.Name) > 128 || v.MinuteDays < 1 || v.MinuteDays > 365 || v.DailyDays < 1 || v.DailyDays > 3650 || v.EventDays < 1 || v.EventDays > 365 {
		fail(w, 400, "Invalid name or retention period")
		return
	}
	if e := v.Network.Validate(); e != nil {
		fail(w, 400, e.Error())
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	old, e := d.Store.LoadSettings()
	if e != nil {
		fail(w, 503, "Settings unavailable")
		return
	}
	if old.Applying {
		fail(w, 409, "A restart is already pending")
		return
	}
	old.Name = v.Name
	old.MinuteDays = v.MinuteDays
	old.DailyDays = v.DailyDays
	old.EventDays = v.EventDays
	if v.Network != old.Network {
		network := v.Network
		old.Pending = &network
	}
	if e = d.Store.SaveSettings(old); e != nil {
		fail(w, 503, "Cannot save settings")
		return
	}
	_ = d.Store.Event("admin", "Server settings saved", "")
	jsonReply(w, 200, old)
}
func (d *Dashboard) discard(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, e := d.Store.LoadSettings()
	if e != nil || v.Applying {
		fail(w, 409, "Settings unavailable or already applying")
		return
	}
	v.Pending = nil
	if d.Store.SaveSettings(v) != nil {
		fail(w, 503, "Cannot discard settings")
		return
	}
	jsonReply(w, 200, v)
}
func (d *Dashboard) apply(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, e := d.Store.LoadSettings()
	if e != nil || v.Pending == nil || v.Applying {
		fail(w, 409, "No pending network settings")
		return
	}
	if e = v.Pending.Validate(); e != nil {
		fail(w, 400, e.Error())
		return
	}
	if v.Pending.Routing {
		if _, e = net.InterfaceByName(v.Pending.Egress); e != nil {
			fail(w, 400, "Egress interface does not exist")
			return
		}
	}
	if d.Restart == nil {
		fail(w, 503, "Restart unavailable")
		return
	}
	previous := v.Network
	v.Previous = &previous
	v.Network = *v.Pending
	v.Pending = nil
	v.Applying = true
	if d.Store.SaveSettings(v) != nil {
		fail(w, 503, "Cannot apply settings")
		return
	}
	_ = d.Store.Event("admin", "Applying network settings and restarting", "")
	jsonReply(w, 202, map[string]bool{"restarting": true})
	go func() { time.Sleep(300 * time.Millisecond); d.Restart() }()
}
func (d *Dashboard) Collect(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	prune := time.NewTicker(time.Hour)
	defer prune.Stop()
	d.sample()
	for {
		select {
		case <-ctx.Done():
			d.sample()
			return
		case <-ticker.C:
			d.sample()
		case <-prune.C:
			if d.Store.Prune() != nil {
				d.mu.Lock()
				d.collectionError = true
				d.mu.Unlock()
			}
		}
	}
}
func (d *Dashboard) sample() {
	sessions := d.Control.Snapshot()
	failed := false
	for _, c := range sessions {
		if d.Store.RecordSession(c) != nil {
			failed = true
		}
	}
	var totals struct {
		Upload   uint64
		Download uint64
	}
	if d.Store.DB.Model(&serverstate.Device{}).Select("COALESCE(SUM(upload),0) AS upload, COALESCE(SUM(download),0) AS download").Scan(&totals).Error != nil {
		failed = true
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now().UTC()
	if !failed {
		if !d.sampled.IsZero() {
			seconds := now.Sub(d.sampled).Seconds()
			if seconds > 0 && totals.Upload >= d.previousUp && totals.Download >= d.previousDown {
				d.uploadRate = float64(totals.Upload-d.previousUp) / seconds
				d.downloadRate = float64(totals.Download-d.previousDown) / seconds
			}
		}
		d.previousUp = totals.Upload
		d.previousDown = totals.Download
		d.sampled = now
	}
	d.collectionError = failed
}

// Certificate is distinct from the pinned VPN identity; changing dashboard hosts cannot invalidate VPN profiles.
func Certificate(directory, host string) (tls.Certificate, error) {
	path := filepath.Join(directory, "dashboard-tls.pem")
	if b, e := os.ReadFile(path); e == nil {
		if cert, e := tls.X509KeyPair(b, b); e == nil {
			if leaf, e := x509.ParseCertificate(cert.Certificate[0]); e == nil && leaf.VerifyHostname(host) == nil && time.Now().Before(leaf.NotAfter) {
				return cert, nil
			}
		}
	}
	key, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return tls.Certificate{}, e
	}
	serial, e := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if e != nil {
		return tls.Certificate{}, e
	}
	template := x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "MorphNet dashboard"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(2, 0, 0), KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")}}
	if ip := net.ParseIP(host); ip != nil {
		template.IPAddresses = append(template.IPAddresses, ip)
	} else {
		template.DNSNames = append(template.DNSNames, host)
	}
	der, e := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if e != nil {
		return tls.Certificate{}, e
	}
	keyDER, e := x509.MarshalPKCS8PrivateKey(key)
	if e != nil {
		return tls.Certificate{}, e
	}
	data := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	f, e := os.CreateTemp(directory, ".dashboard-cert-*")
	if e != nil {
		return tls.Certificate{}, e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return tls.Certificate{}, e
	}
	if ce != nil {
		return tls.Certificate{}, ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return tls.Certificate{}, e
	}
	return tls.X509KeyPair(data, data)
}
func Serve(ctx context.Context, listener net.Listener, certificate tls.Certificate, handler http.Handler) error {
	server := &http.Server{Handler: handler, TLSConfig: &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{certificate}}, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 8192}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if server.Shutdown(timeout) != nil {
				_ = server.Close()
			}
		case <-done:
		}
	}()
	e := server.ServeTLS(listener, "", "")
	close(done)
	if errors.Is(e, http.ErrServerClosed) {
		return nil
	}
	return e
}

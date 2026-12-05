// Package serverstate owns private persistent server management state.
package serverstate

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Kamyab7/MorphNet/internal/connection"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const SchemaVersion = 1

type Admin struct {
	ID           uint   `gorm:"primaryKey"`
	Username     string `gorm:"uniqueIndex"`
	PasswordHash string `json:"-"`
}
type AdminSession struct {
	Hash      string `gorm:"primaryKey" json:"-"`
	CSRF      string `json:"-"`
	CreatedAt time.Time
	LastSeen  time.Time
}
type Device struct {
	ID        string     `gorm:"primaryKey" json:"id"`
	Name      string     `json:"name"`
	TokenHash string     `gorm:"uniqueIndex" json:"-"`
	Legacy    bool       `json:"legacy"`
	Revoked   bool       `json:"revoked"`
	ExpiresAt *time.Time `json:"expiresAt"`
	CreatedAt time.Time  `json:"createdAt"`
	Upload    uint64     `json:"upload"`
	Download  uint64     `json:"download"`
	LastSeen  *time.Time `json:"lastSeen"`
}
type Connection struct {
	Device    *Device    `gorm:"foreignKey:DeviceID;references:ID;constraint:OnDelete:RESTRICT" json:"-"`
	ID        string     `gorm:"primaryKey" json:"id"`
	DeviceID  string     `gorm:"index" json:"deviceId"`
	StartedAt time.Time  `json:"startedAt"`
	EndedAt   *time.Time `gorm:"index" json:"endedAt"`
	LastSeen  time.Time  `json:"lastSeen"`
	IPv4      string     `json:"ipv4"`
	IPv6      string     `json:"ipv6"`
	Ready     bool       `json:"ready"`
	Upload    uint64     `json:"upload"`
	Download  uint64     `json:"download"`
}
type Bucket struct {
	Device     *Device   `gorm:"foreignKey:DeviceID;references:ID;constraint:OnDelete:RESTRICT" json:"-"`
	ID         uint      `gorm:"primaryKey" json:"-"`
	DeviceID   string    `gorm:"uniqueIndex:bucket" json:"deviceId"`
	At         time.Time `gorm:"uniqueIndex:bucket;index" json:"at"`
	Resolution string    `gorm:"uniqueIndex:bucket" json:"resolution"`
	Upload     uint64    `json:"upload"`
	Download   uint64    `json:"download"`
}
type Event struct {
	ID       uint      `gorm:"primaryKey" json:"id"`
	At       time.Time `gorm:"index" json:"at"`
	Kind     string    `gorm:"index" json:"kind"`
	Message  string    `json:"message"`
	DeviceID string    `json:"deviceId"`
}
type Network struct {
	Listen          string `json:"listen"`
	Advertise       string `json:"advertise"`
	UDPListen       string `json:"udpListen"`
	UDPAdvertise    string `json:"udpAdvertise"`
	DashboardListen string `json:"dashboardListen"`
	Egress          string `json:"egress"`
	Routing         bool   `json:"routing"`
}
type Settings struct {
	Name       string   `json:"name"`
	Network    Network  `json:"network"`
	Pending    *Network `json:"pending"`
	Previous   *Network `json:"-"`
	Applying   bool     `json:"applying"`
	MinuteDays int      `json:"minuteDays"`
	DailyDays  int      `json:"dailyDays"`
	EventDays  int      `json:"eventDays"`
}
type settingRow struct {
	ID   uint `gorm:"primaryKey"`
	Data string
}
type migration struct {
	ID uint `gorm:"primaryKey"`
}
type Store struct {
	DB        *gorm.DB
	Directory string
	mu        sync.Mutex
}

func Secret() string {
	var b [32]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic("secure randomness unavailable")
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func Hash(s string) string { b := sha256.Sum256([]byte(s)); return hex.EncodeToString(b[:]) }
func Open(directory string) (*Store, error) {
	if e := os.MkdirAll(directory, 0700); e != nil {
		return nil, e
	}
	if e := os.Chmod(directory, 0700); e != nil {
		return nil, e
	}
	path := filepath.Join(directory, "dashboard.db")
	if st, e := os.Lstat(path); e == nil && (!st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0) {
		return nil, errors.New("invalid database file")
	}
	db, e := gorm.Open(sqlite.Open("file:"+url.PathEscape(path)+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000&_txlock=immediate"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		return nil, errors.New("cannot open dashboard database")
	}
	sql, e := db.DB()
	if e != nil {
		return nil, e
	}
	sql.SetMaxOpenConns(1)
	fail := func(err error) (*Store, error) { sql.Close(); return nil, err }
	if e = os.Chmod(path, 0600); e != nil {
		return fail(e)
	}
	var version int
	if db.Migrator().HasTable(&migration{}) {
		if e = db.Model(&migration{}).Select("COALESCE(MAX(id),0)").Scan(&version).Error; e != nil {
			return fail(e)
		}
	}
	if version > SchemaVersion {
		return fail(errors.New("database schema newer than this server; restore a matching backup"))
	}
	if version < SchemaVersion {
		backup := path + fmt.Sprintf(".before-v%d", SchemaVersion)
		if _, e := os.Stat(backup); errors.Is(e, os.ErrNotExist) {
			if e = db.Exec("VACUUM INTO ?", backup).Error; e != nil {
				return fail(errors.New("cannot back up dashboard database"))
			}
			if e = os.Chmod(backup, 0600); e != nil {
				return fail(e)
			}
		}
		e = db.Transaction(func(tx *gorm.DB) error {
			if e := tx.AutoMigrate(&migration{}, &Admin{}, &AdminSession{}, &Device{}, &Connection{}, &Bucket{}, &Event{}, &settingRow{}); e != nil {
				return e
			}
			return tx.Create(&migration{ID: SchemaVersion}).Error
		})
		if e != nil {
			return fail(errors.New("dashboard migration failed"))
		}
	}
	for _, privatePath := range []string{path, path + "-wal", path + "-shm"} {
		if e := os.Chmod(privatePath, 0600); e != nil && !errors.Is(e, os.ErrNotExist) {
			return fail(e)
		}
	}
	s := &Store{DB: db, Directory: directory}
	return s, nil
}
func (s *Store) Close() error {
	db, e := s.DB.DB()
	if e != nil {
		return e
	}
	return db.Close()
}
func (s *Store) Bootstrap() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.DB.Transaction(func(tx *gorm.DB) error {
		var count int64
		if e := tx.Model(&Admin{}).Count(&count).Error; e != nil {
			return e
		}
		if count > 0 {
			return nil
		}
		password := Secret()
		hash, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if e != nil {
			return e
		}
		if e = privateWrite(filepath.Join(s.Directory, "admin-bootstrap.txt"), []byte("Username: admin\nPassword: "+password+"\n")); e != nil {
			return e
		}
		return tx.Create(&Admin{Username: "admin", PasswordHash: string(hash)}).Error
	})
}
func privateWrite(path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".state-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	return os.Rename(f.Name(), path)
}
func (s *Store) ResetPassword(password string) error { return s.setPassword("", password, false) }
func (s *Store) ChangePassword(current, password string) error {
	return s.setPassword(current, password, true)
}
func (s *Store) setPassword(current, password string, verify bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(password) < 12 || len(password) > 72 {
		return errors.New("password must contain 12–72 bytes")
	}
	hash, e := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if e != nil {
		return e
	}
	e = s.DB.Transaction(func(tx *gorm.DB) error {
		var admin Admin
		if e := tx.Where("username = ?", "admin").First(&admin).Error; e != nil {
			return e
		}
		if verify && bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(current)) != nil {
			return errors.New("current password is incorrect")
		}
		if e := tx.Model(&admin).Update("password_hash", string(hash)).Error; e != nil {
			return e
		}
		return tx.Where("1 = 1").Delete(&AdminSession{}).Error
	})
	if e == nil {
		_ = os.Remove(filepath.Join(s.Directory, "admin-bootstrap.txt"))
	}
	return e
}
func (s *Store) CheckPassword(username, password string) bool {
	var a Admin
	if s.DB.Where("username = ?", username).First(&a).Error != nil {
		_ = bcrypt.CompareHashAndPassword([]byte("$2a$10$7EqJtq98hPqEX7fNZaFWoO5IKTc9qYNeq8DGjL8g5fBv6kVsV.5xG"), []byte(password))
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte(password)) == nil
}
func (s *Store) Event(kind, message, device string) error {
	return s.DB.Create(&Event{At: time.Now().UTC(), Kind: kind, Message: message, DeviceID: device}).Error
}
func (s *Store) Seed(legacyToken string, initial Settings) error {
	initial.MinuteDays = 30
	initial.DailyDays = 365
	initial.EventDays = 30
	return s.DB.Transaction(func(tx *gorm.DB) error {
		var n int64
		if e := tx.Model(&settingRow{}).Count(&n).Error; e != nil {
			return e
		}
		if n == 0 {
			b, _ := json.Marshal(initial)
			if e := tx.Create(&settingRow{ID: 1, Data: string(b)}).Error; e != nil {
				return e
			}
		}
		var d Device
		e := tx.First(&d, "id = ?", "legacy").Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			return tx.Create(&Device{ID: "legacy", Name: "Legacy shared access", TokenHash: Hash(legacyToken), Legacy: true, CreatedAt: time.Now().UTC()}).Error
		}
		return e
	})
}
func (s *Store) Settings() (Settings, error) {
	var r settingRow
	var v Settings
	if e := s.DB.First(&r, 1).Error; e != nil {
		return v, e
	}
	e := json.Unmarshal([]byte(r.Data), &v)
	return v, e
}

// persistedSettings includes rollback state that is intentionally absent from HTTP responses.
type persistedSettings struct {
	Settings
	PreviousNetwork *Network `json:"previous"`
}

func (s *Store) SaveSettings(v Settings) error {
	b, e := json.Marshal(persistedSettings{Settings: v, PreviousNetwork: v.Previous})
	if e != nil {
		return e
	}
	return s.DB.Save(&settingRow{ID: 1, Data: string(b)}).Error
}
func (s *Store) LoadSettings() (Settings, error) {
	var r settingRow
	var v persistedSettings
	if e := s.DB.First(&r, 1).Error; e != nil {
		return v.Settings, e
	}
	e := json.Unmarshal([]byte(r.Data), &v)
	v.Settings.Previous = v.PreviousNetwork
	return v.Settings, e
}
func (s *Store) Authenticate(token string) (string, bool) {
	var d Device
	if s.DB.Where("token_hash = ? AND revoked = ?", Hash(token), false).First(&d).Error != nil {
		return "", false
	}
	return d.ID, d.ExpiresAt == nil || time.Now().Before(*d.ExpiresAt)
}
func (s *Store) Allowed(id string) bool {
	var d Device
	return s.DB.First(&d, "id = ?", id).Error == nil && !d.Revoked && (d.ExpiresAt == nil || time.Now().Before(*d.ExpiresAt))
}
func (s *Store) NewDevice(name string, expiry *time.Time) (Device, string, error) {
	token := Secret()
	d := Device{ID: Secret()[:22], Name: strings.TrimSpace(name), TokenHash: Hash(token), ExpiresAt: expiry, CreatedAt: time.Now().UTC()}
	if d.Name == "" || len(d.Name) > 128 || expiry != nil && !expiry.After(time.Now()) {
		return d, "", errors.New("provide a name of 1–128 bytes and a future expiry")
	}
	e := s.DB.Create(&d).Error
	return d, token, e
}
func (s *Store) Devices() ([]Device, error) {
	var d []Device
	e := s.DB.Order("created_at DESC").Find(&d).Error
	return d, e
}
func (s *Store) OpenSession(id, device string, at time.Time) error {
	return s.DB.Create(&Connection{ID: id, DeviceID: device, StartedAt: at, LastSeen: at}).Error
}
func (s *Store) RecordSession(c Connection) error {
	return s.DB.Transaction(func(tx *gorm.DB) error {
		var old Connection
		if e := tx.First(&old, "id = ?", c.ID).Error; e != nil {
			return e
		}
		// A periodic snapshot may race final disconnect persistence. Never reopen
		// a closed session or reduce an already persisted counter.
		if old.EndedAt != nil && c.EndedAt == nil {
			return nil
		}
		if c.Upload < old.Upload {
			c.Upload = old.Upload
		}
		if c.Download < old.Download {
			c.Download = old.Download
		}
		// Counters belong to a control session and survive transport grant renewal.
		up, down := uint64(0), uint64(0)
		if c.Upload >= old.Upload {
			up = c.Upload - old.Upload
		}
		if c.Download >= old.Download {
			down = c.Download - old.Download
		}
		c.DeviceID = old.DeviceID
		c.StartedAt = old.StartedAt
		if e := tx.Save(&c).Error; e != nil {
			return e
		}
		if e := tx.Model(&Device{}).Where("id = ?", c.DeviceID).Updates(map[string]any{"upload": gorm.Expr("upload + ?", up), "download": gorm.Expr("download + ?", down), "last_seen": c.LastSeen}).Error; e != nil {
			return e
		}
		for _, resolution := range []string{"minute", "day"} {
			at := time.Now().UTC().Truncate(time.Minute)
			if resolution == "day" {
				at = at.Truncate(24 * time.Hour)
			}
			b := Bucket{DeviceID: c.DeviceID, At: at, Resolution: resolution, Upload: up, Download: down}
			if e := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "device_id"}, {Name: "at"}, {Name: "resolution"}}, DoUpdates: clause.Assignments(map[string]any{"upload": gorm.Expr("upload + ?", up), "download": gorm.Expr("download + ?", down)})}).Create(&b).Error; e != nil {
				return e
			}
		}
		return nil
	})
}
func (s *Store) RecoverSessions() error {
	now := time.Now().UTC()
	return s.DB.Model(&Connection{}).Where("ended_at IS NULL").Updates(map[string]any{"ended_at": now, "ready": false}).Error
}
func (s *Store) Prune() error {
	v, e := s.Settings()
	if e != nil {
		return e
	}
	return s.DB.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		for _, r := range []struct {
			resolution string
			days       int
		}{{"minute", v.MinuteDays}, {"day", v.DailyDays}} {
			if e := tx.Where("resolution = ? AND at < ?", r.resolution, now.AddDate(0, 0, -r.days)).Delete(&Bucket{}).Error; e != nil {
				return e
			}
		}
		if e := tx.Where("at < ?", now.AddDate(0, 0, -v.EventDays)).Delete(&Event{}).Error; e != nil {
			return e
		}
		if e := tx.Where("ended_at < ?", now.AddDate(0, 0, -v.EventDays)).Delete(&Connection{}).Error; e != nil {
			return e
		}
		return tx.Where("last_seen < ? OR created_at < ?", now.Add(-30*time.Minute), now.Add(-24*time.Hour)).Delete(&AdminSession{}).Error
	})
}

var iface = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,14}$`)

func (n Network) Validate() error {
	for _, v := range []string{n.Listen, n.UDPListen, n.DashboardListen} {
		host, port, e := net.SplitHostPort(v)
		if e != nil {
			return errors.New("listeners require host:port")
		}
		p, e := strconv.Atoi(port)
		if e != nil || p < 1024 || p > 65535 {
			return errors.New("listener ports must be 1024–65535")
		}
		if host != "" && net.ParseIP(host) == nil {
			return errors.New("bind addresses must be local IP literals")
		}
	}
	if n.Listen == n.DashboardListen {
		return errors.New("dashboard and VPN listeners must differ")
	}
	for _, v := range []string{n.Advertise, n.UDPAdvertise} {
		profile := connection.Profile{Endpoint: v, Fingerprint: strings.Repeat("0", 64), Token: strings.Repeat("A", 43)}
		if profile.Validate() != nil {
			return errors.New("invalid advertised endpoint; use host:port")
		}
		host, port, e := net.SplitHostPort(v)
		if e != nil || host == "" {
			return errors.New("advertised endpoints require host:port")
		}
		p, e := strconv.Atoi(port)
		if e != nil || p < 1024 || p > 65535 {
			return errors.New("invalid advertised port")
		}
		if strings.ContainsAny(host, " /\\\n\r\t") {
			return errors.New("invalid advertised hostname")
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsUnspecified() || ip.IsMulticast()) {
			return errors.New("invalid advertised IP")
		}
	}
	if n.Routing && (!iface.MatchString(n.Egress) || strings.HasPrefix(n.Egress, "mn-")) {
		return errors.New("invalid egress interface")
	}
	return nil
}

// Login serializes password verification and session issuance with password resets.
func (s *Store) Login(username, password string) (AdminSession, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var session AdminSession
	token := Secret()
	e := s.DB.Transaction(func(tx *gorm.DB) error {
		var admin Admin
		if len(password) > 72 || tx.Where("username = ?", username).First(&admin).Error != nil {
			return errors.New("invalid credentials")
		}
		if bcrypt.CompareHashAndPassword([]byte(admin.PasswordHash), []byte(password)) != nil {
			return errors.New("invalid credentials")
		}
		now := time.Now().UTC()
		session = AdminSession{Hash: Hash(token), CSRF: Secret(), CreatedAt: now, LastSeen: now}
		return tx.Create(&session).Error
	})
	return session, token, e
}

package serverstate

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	if e = s.Bootstrap(); e != nil {
		t.Fatal(e)
	}
	if e = s.Seed(Secret(), Settings{Name: "Test", Network: Network{Listen: "127.0.0.1:18443", Advertise: "127.0.0.1:18443", UDPListen: "127.0.0.1:18443", UDPAdvertise: "127.0.0.1:18443", DashboardListen: "127.0.0.1:18444"}}); e != nil {
		t.Fatal(e)
	}
	return s
}
func TestBootstrapRecoveryAndPasswordChange(t *testing.T) {
	s := testStore(t)
	b, e := os.ReadFile(filepath.Join(s.Directory, "admin-bootstrap.txt"))
	if e != nil {
		t.Fatal(e)
	}
	password := strings.TrimSpace(strings.Split(string(b), "Password: ")[1])
	if !s.CheckPassword("admin", password) {
		t.Fatal("bootstrap password unusable")
	}
	if e = s.Bootstrap(); e != nil {
		t.Fatal(e)
	}
	after, _ := os.ReadFile(filepath.Join(s.Directory, "admin-bootstrap.txt"))
	if string(after) != string(b) {
		t.Fatal("bootstrap reset existing password")
	}
	session, token, e := s.Login("admin", password)
	if e != nil || session.Hash != Hash(token) {
		t.Fatal(e)
	}
	if e = s.ResetPassword("a-new-secure-password"); e != nil {
		t.Fatal(e)
	}
	var n int64
	s.DB.Model(&AdminSession{}).Count(&n)
	if n != 0 || s.CheckPassword("admin", password) || !s.CheckPassword("admin", "a-new-secure-password") {
		t.Fatal("password change did not revoke sessions")
	}
	if _, e = os.Stat(filepath.Join(s.Directory, "admin-bootstrap.txt")); !os.IsNotExist(e) {
		t.Fatal("bootstrap secret retained")
	}
	for _, name := range []string{"dashboard.db", "dashboard.db.before-v1"} {
		info, e := os.Stat(filepath.Join(s.Directory, name))
		if e != nil || info.Mode().Perm() != 0600 {
			t.Fatal("database permissions", e)
		}
	}
}
func TestCredentialsExpiryAndAccounting(t *testing.T) {
	s := testStore(t)
	d, token, e := s.NewDevice("laptop", nil)
	if e != nil {
		t.Fatal(e)
	}
	if id, ok := s.Authenticate(token); !ok || id != d.ID {
		t.Fatal("credential rejected")
	}
	var stored Device
	s.DB.First(&stored, "id = ?", d.ID)
	if stored.TokenHash == token {
		t.Fatal("plaintext token stored")
	}
	now := time.Now().UTC()
	if e = s.OpenSession("one", d.ID, now); e != nil {
		t.Fatal(e)
	}
	c := Connection{ID: "one", LastSeen: now, Upload: 10, Download: 20}
	if e = s.RecordSession(c); e != nil {
		t.Fatal(e)
	}
	c.Upload = 25
	c.Download = 40
	if e = s.RecordSession(c); e != nil {
		t.Fatal(e)
	}
	c.EndedAt = &now
	if e = s.RecordSession(c); e != nil {
		t.Fatal(e)
	}
	c.EndedAt = nil
	c.Upload = 10
	if e = s.RecordSession(c); e != nil {
		t.Fatal(e)
	}
	s.DB.First(&stored, "id = ?", d.ID)
	if stored.Upload != 25 || stored.Download != 40 {
		t.Fatal("traffic duplicated or lost", stored)
	}
	var connection Connection
	s.DB.First(&connection, "id = ?", "one")
	if connection.EndedAt == nil {
		t.Fatal("stale snapshot reopened connection")
	}
	var totals struct {
		Upload   uint64
		Download uint64
	}
	s.DB.Model(&Bucket{}).Where("resolution = ?", "minute").Select("SUM(upload) AS upload,SUM(download) AS download").Scan(&totals)
	if totals.Upload != 25 || totals.Download != 40 {
		t.Fatal("bucket deltas incorrect")
	}
	past := now.Add(-time.Hour)
	s.DB.Model(&stored).Update("expires_at", past)
	if _, ok := s.Authenticate(token); ok || s.Allowed(d.ID) {
		t.Fatal("expired credential accepted")
	}
}
func TestSettingsRollbackAndRetention(t *testing.T) {
	s := testStore(t)
	v, e := s.LoadSettings()
	if e != nil {
		t.Fatal(e)
	}
	previous := v.Network
	v.Previous = &previous
	v.Network.Listen = "127.0.0.1:19443"
	v.Applying = true
	if e = s.SaveSettings(v); e != nil {
		t.Fatal(e)
	}
	got, e := s.LoadSettings()
	if e != nil || got.Previous == nil || *got.Previous != previous || !got.Applying {
		t.Fatal("rollback state lost", e)
	}

	old := time.Now().UTC().AddDate(0, 0, -400)
	s.DB.Create(&Bucket{DeviceID: "legacy", At: old, Resolution: "minute", Upload: 99})
	s.DB.Create(&Event{At: old, Kind: "test"})
	s.DB.Model(&Device{}).Where("id = ?", "legacy").Update("upload", 99)
	if e = s.Prune(); e != nil {
		t.Fatal(e)
	}
	var n int64
	s.DB.Model(&Bucket{}).Count(&n)
	if n != 0 {
		t.Fatal("expired bucket retained")
	}
	var d Device
	s.DB.First(&d, "id = ?", "legacy")
	if d.Upload != 99 {
		t.Fatal("lifetime totals pruned")
	}
}
func TestNewerSchemaRefused(t *testing.T) {
	s := testStore(t)
	dir := s.Directory
	if e := s.DB.Create(&migration{ID: 99}).Error; e != nil {
		t.Fatal(e)
	}
	if _, e := Open(dir); e == nil {
		t.Fatal("newer database accepted")
	}
}

func TestMigrationFailureLeavesOriginalDataAndBackup(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "dashboard.db")
	db, e := sql.Open("sqlite3", path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec("CREATE TABLE devices (id TEXT PRIMARY KEY, token_hash TEXT); INSERT INTO devices VALUES ('one','duplicate'),('two','duplicate')"); e != nil {
		t.Fatal(e)
	}
	db.Close()
	if store, e := Open(directory); e == nil {
		store.Close()
		t.Fatal("migration accepted duplicate unique credentials")
	}
	db, e = sql.Open("sqlite3", path)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	var count int
	if e = db.QueryRow("SELECT COUNT(*) FROM devices").Scan(&count); e != nil || count != 2 {
		t.Fatal("migration failure lost original data", e, count)
	}
	if _, e = os.Stat(path + ".before-v1"); e != nil {
		t.Fatal("migration backup missing", e)
	}
	if _, e = db.Exec("DELETE FROM devices WHERE id = 'two'"); e != nil {
		t.Fatal(e)
	}
	store, e := Open(directory)
	if e != nil {
		t.Fatal("migration could not be retried after resolving conflict", e)
	}
	store.Close()
}

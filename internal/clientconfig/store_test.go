package clientconfig

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Kamyab7/MorphNet/internal/connection"
)

func invitation(t *testing.T, endpoint string) string {
	t.Helper()
	value, err := connection.Encode(connection.Profile{Endpoint: endpoint, Fingerprint: strings.Repeat("a", 64), Token: base64.RawURLEncoding.EncodeToString(make([]byte, 32))})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPersistenceSelectionAndRemoval(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &Store{}
	empty, err := s.List()
	if err != nil || len(empty.Profiles) != 0 || empty.Selected != "" {
		t.Fatalf("initial configs: %#v, %v", empty, err)
	}
	a := invitation(t, "nl.example.com:8443")
	b := invitation(t, "de.example.com:8443")
	first, err := s.Save("Amsterdam", "nl", a)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Save("Frankfurt", "DE", b)
	if err != nil {
		t.Fatal(err)
	}
	if len(second.Profiles) != 2 || second.Selected == first.Selected {
		t.Fatal("new config was not selected")
	}
	// A fresh store represents an application restart.
	reopened := &Store{}
	loaded, err := reopened.List()
	if err != nil || loaded.Selected != second.Selected || loaded.Profiles[0].Connection != a || loaded.Profiles[0].Country != "NL" {
		t.Fatalf("configs did not survive restart: %v", err)
	}
	selected, err := reopened.Select(first.Selected)
	if err != nil || selected.Selected != first.Selected {
		t.Fatal("selection failed", err)
	}
	updated, err := reopened.Save("Home", "NL", a)
	if err != nil || len(updated.Profiles) != 2 || updated.Selected != first.Selected || updated.Profiles[0].Name != "Home" {
		t.Fatal("duplicate invitation should update existing profile", err)
	}
	removed, err := reopened.Delete(first.Selected)
	if err != nil || len(removed.Profiles) != 1 || removed.Selected != second.Selected {
		t.Fatal("delete did not select remaining profile", err)
	}
	removed, err = reopened.Delete(second.Selected)
	if err != nil || len(removed.Profiles) != 0 || removed.Selected != "" {
		t.Fatal("last profile not cleared", err)
	}
	for _, target := range []struct {
		path string
		mode os.FileMode
	}{{"", 0700}, {"configs.json", 0600}} {
		path, _ := configPath()
		info, err := os.Stat(filepath.Join(filepath.Dir(path), target.path))
		if err != nil || info.Mode().Perm() != target.mode {
			t.Fatal("unexpected storage permissions", err)
		}
	}
}

func TestInvalidWritesPreserveConfigs(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	s := &Store{}
	valid := invitation(t, "vpn.example.com:8443")
	if _, err := s.Save("VPN", "", valid); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][3]string{{"VPN", "NL", "morphnet://invalid-secret"}, {strings.Repeat("x", 101), "NL", valid}, {"VPN", "invalid", valid}} {
		if _, err := s.Save(args[0], args[1], args[2]); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("expected safe validation error")
		}
	}
	if _, err := s.Select("missing"); err == nil {
		t.Fatal("selected missing config")
	}
	if _, err := s.Delete("missing"); err == nil {
		t.Fatal("removed missing config")
	}
	got, err := s.List()
	if err != nil || len(got.Profiles) != 1 || got.Profiles[0].Name != "VPN" {
		t.Fatal("invalid write changed configs", err)
	}
	path, _ := configPath()
	if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save("VPN", "NL", valid); err == nil {
		t.Fatal("overwrote unreadable configs")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "broken" {
		t.Fatal("corrupt data was overwritten")
	}
}

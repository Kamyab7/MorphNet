package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
)

type invitationWriter struct{ values chan string }

func (w invitationWriter) Write(data []byte) (int, error) {
	w.values <- strings.TrimSpace(string(data))
	return len(data), nil
}
func launch(t *testing.T, directory string) (connection.Profile, func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	output := invitationWriter{make(chan string, 1)}
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"--listen", "127.0.0.1:0", "--state-dir", directory}, output, io.Discard)
	}()
	var value string
	select {
	case value = <-output.values:
	case err := <-done:
		cancel()
		t.Fatal("startup failed", err)
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("no connection string printed")
	}
	profile, err := connection.Parse(value)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	return profile, func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(6 * time.Second):
			t.Error("server did not stop")
		}
	}
}
func TestServerCommandStartupAndRestart(t *testing.T) {
	directory := t.TempDir()
	profile, stop := launch(t, directory)
	client, err := control.NewClient(profile)
	if err != nil {
		t.Fatal(err)
	}
	session, err := client.Connect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if session.Server.VPNAvailable || len(session.Server.Protocols) != 1 || session.Server.Protocols[0] != "morphweft-v1" {
		t.Fatal("unexpected protocol")
	}
	client.Close()
	stop()
	restarted, stopAgain := launch(t, directory)
	defer stopAgain()
	if restarted.Token != profile.Token || restarted.Fingerprint != profile.Fingerprint {
		t.Fatal("credentials changed on restart")
	}
}
func TestInvalidStartupOptions(t *testing.T) {
	for _, args := range [][]string{{"--listen", ":0"}, {"--advertise", "https://not-an-endpoint"}, {"--listen", "not-an-address"}, {"unexpected"}} {
		if err := run(context.Background(), args, io.Discard, io.Discard); err == nil {
			t.Fatal("invalid arguments accepted")
		}
	}
}

type countedOutput struct{ writes atomic.Int64 }

func (w *countedOutput) Write(p []byte) (int, error) { w.writes.Add(1); return len(p), nil }

func TestPrivateConnectionFileFirstStartAndRestart(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "new-state-directory")
	start := func() (connection.Profile, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		output := &countedOutput{}
		go func() {
			done <- run(ctx, []string{"--listen", "127.0.0.1:0", "--state-dir", directory, "--write-connection-file"}, output, io.Discard)
		}()
		stopped := false
		stop := func() {
			if stopped {
				return
			}
			stopped = true
			cancel()
			if e := <-done; e != nil {
				t.Error(e)
			}
			if output.writes.Load() != 0 {
				t.Error("private connection string was sent to stdout")
			}
		}
		t.Cleanup(stop)
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			b, e := os.ReadFile(filepath.Join(directory, "connection.txt"))
			if e == nil {
				p, e := connection.Parse(strings.TrimSpace(string(b)))
				if e == nil {
					// A previous file can exist during restart; accept only the new listener.
					client, e := control.NewClient(p)
					if e == nil {
						_, e = client.Info(context.Background())
						client.Close()
					}
					if e == nil {
						return p, stop
					}
				}
			}
			select {
			case e := <-done:
				stopped = true
				cancel()
				t.Fatalf("server failed before file readiness: %v", e)
			case <-time.After(5 * time.Millisecond):
			}
		}
		t.Fatal("private connection file did not become ready")
		return connection.Profile{}, stop
	}
	first, stop := start()
	info, e := os.Stat(filepath.Join(directory, "connection.txt"))
	if e != nil {
		t.Fatal(e)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("connection file permissions: %o", info.Mode().Perm())
	}
	stop()
	// Stopping the service must leave the complete connection file intact.
	b, e := os.ReadFile(filepath.Join(directory, "connection.txt"))
	if e != nil || !strings.HasPrefix(string(b), "morphnet://v1/") {
		t.Fatal("shutdown lost private output", e)
	}
	second, stop := start()
	defer stop()
	if first.Token != second.Token || first.Fingerprint != second.Fingerprint {
		t.Fatal("restart replaced credentials")
	}
}

func TestConnectionFileReplacementAndWriteFailure(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "connection.txt")
	if e := os.WriteFile(path, []byte("old-complete-file"), 0644); e != nil {
		t.Fatal(e)
	}
	if e := writeConnectionFile(directory, "private-new-value"); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "private-new-value\n" {
		t.Fatal("incomplete credential file", e)
	}
	st, e := os.Stat(path)
	if e != nil || st.Mode().Perm() != 0600 {
		t.Fatal("replacement not private", e)
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if e = os.Mkdir(path, 0700); e != nil {
		t.Fatal(e)
	}
	e = writeConnectionFile(directory, "private-failure-secret")
	if e == nil || strings.Contains(e.Error(), "private-failure-secret") {
		t.Fatal("write failure accepted or disclosed credentials")
	}
	entries, e := os.ReadDir(directory)
	if e != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatal("temporary credential file leaked", e)
	}
}

func TestPrivateConnectionFilePreservedWhenTransportStartupFails(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "connection.txt")
	if e := os.WriteFile(path, []byte("previous-private-file\n"), 0600); e != nil {
		t.Fatal(e)
	}
	output := &countedOutput{}
	err := run(context.Background(), []string{"--listen", "127.0.0.1:0", "--udp-listen", "invalid-address", "--state-dir", directory, "--write-connection-file"}, output, io.Discard)
	if err == nil {
		t.Fatal("invalid transport was accepted")
	}
	b, e := os.ReadFile(path)
	if e != nil || string(b) != "previous-private-file\n" || output.writes.Load() != 0 {
		t.Fatal("failed startup changed or logged private output", e)
	}
}

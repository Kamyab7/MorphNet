package main

import (
	"context"
	"io"
	"strings"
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

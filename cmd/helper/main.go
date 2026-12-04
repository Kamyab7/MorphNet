//go:build linux

// morphnet-helper is installed as a root-owned systemd service, never setuid.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/Kamyab7/MorphNet/internal/netroute"
)

func main() {
	uid := flag.Int("uid", -1, "authorized desktop UID (required)")
	cleanup := flag.Bool("cleanup", false, "recover owned resources and exit")
	flag.Parse()
	if flag.NArg() != 0 {
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if e := netroute.RunHelper(ctx, *uid, *cleanup); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

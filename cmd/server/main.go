package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/Kamyab7/MorphNet/internal/connection"
	"github.com/Kamyab7/MorphNet/internal/control"
	"github.com/Kamyab7/MorphNet/internal/protocol"
	"github.com/Kamyab7/MorphNet/internal/protocol/morphweft"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "MorphNet:", err)
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	flags := flag.NewFlagSet("morphnet-server", flag.ContinueOnError)
	flags.SetOutput(stderr)
	routing := flags.Bool("routing", false, "enable Linux TUN and scoped IPv4 NAT (requires root and forwarding)")
	egress := flags.String("egress", "", "server internet egress interface (required with --routing)")
	cleanup := flags.Bool("cleanup-routing", false, "recover owned Linux network resources and exit")
	listen := flags.String("listen", "127.0.0.1:8443", "HTTPS listen address")
	udpListen := flags.String("udp-listen", "", "MorphWeft UDP listen address (defaults to HTTPS listen address)")
	udpAdvertise := flags.String("udp-advertise", "", "client-reachable UDP host:port (defaults to HTTPS advertised address)")
	advertise := flags.String("advertise", "", "client-reachable host:port (defaults to listen address)")
	stateDir := flags.String("state-dir", "", "private server state directory (default: user config directory/MorphNet/server)")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return fmt.Errorf("invalid server arguments")
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments")
	}
	if *cleanup {
		return cleanupRouting()
	}
	if *routing && *egress == "" {
		return fmt.Errorf("--egress is required with --routing")
	}
	if !*routing && *egress != "" {
		return fmt.Errorf("--egress requires --routing")
	}
	if *stateDir == "" {
		directory, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("cannot determine state directory; use --state-dir")
		}
		*stateDir = filepath.Join(directory, "MorphNet", "server")
	}
	// Validate an explicit advertised endpoint before opening a listener or saving state.
	if *advertise != "" {
		p := connection.Profile{Endpoint: *advertise, Fingerprint: fmt.Sprintf("%064d", 0), Token: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
		if p.Validate() != nil {
			return fmt.Errorf("invalid --advertise; expected a reachable host:port")
		}
	}
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("cannot open listen address")
	}
	defer listener.Close()
	endpoint := *advertise
	if endpoint == "" {
		endpoint = listener.Addr().String()
		host, port, _ := net.SplitHostPort(endpoint)
		if net.ParseIP(host).IsUnspecified() {
			return fmt.Errorf("--advertise is required when listening on a wildcard address (use a reachable host:port)")
		}
		endpoint = net.JoinHostPort(host, port)
	}
	identity, err := control.LoadIdentity(*stateDir)
	if err != nil {
		return err
	}
	profile, err := identity.Profile(endpoint)
	if err != nil {
		return fmt.Errorf("invalid advertised endpoint")
	}
	invitation, err := connection.Encode(profile)
	if err != nil {
		return err
	}
	registry := &protocol.Registry{}
	// Register additional protocol factories here and in the desktop application registry.
	factory := morphweft.Factory{}
	if err := registry.Register(factory); err != nil {
		return err
	}
	if *udpListen == "" {
		*udpListen = listener.Addr().String()
	}
	if *udpAdvertise == "" {
		*udpAdvertise = endpoint
	}
	config, _ := json.Marshal(morphweft.ServerConfig{Listen: *udpListen, Advertise: *udpAdvertise})
	transport, err := factory.NewServer().Start(ctx, config)
	if err != nil {
		return err
	}
	defer transport.Close()
	if *routing {
		transport, err = routeServer(ctx, transport, *egress)
		if err != nil {
			return err
		}
		defer transport.Close()
		go func() { <-transport.(protocol.MonitoredSession).Done(); cancel() }()
	}
	server := control.NewServer(identity, registry)
	if err := server.AttachProtocol(factory.ID(), transport); err != nil {
		return err
	}
	fmt.Fprintln(stderr, "MorphWeft raw UDP transport listening on", *udpListen)
	fmt.Fprintln(stderr, "MorphNet control server listening on", listener.Addr())
	if *routing {
		server.SetRoutingAvailable(true)
		fmt.Fprintln(stderr, "Linux IPv4 forwarding/NAT active; clients block IPv6 internet traffic.")
	} else {
		fmt.Fprintln(stderr, "Copy the connection string into the desktop app. MorphWeft is enabled; device routing is not configured.")
	}
	fmt.Fprintln(stdout, invitation)
	return server.Serve(ctx, listener)
}

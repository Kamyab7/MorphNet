package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/Kamyab7/MorphNet/internal/dashboard"
	"github.com/Kamyab7/MorphNet/internal/serverstate"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync/atomic"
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

var buildVersion = "development"
var errRestart = errors.New("server restart requested")

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	for {
		err := runOnce(ctx, args, stdout, stderr)
		if errors.Is(err, errRestart) && ctx.Err() == nil {
			continue
		}
		return err
	}
}
func runOnce(ctx context.Context, args []string, stdout, stderr io.Writer) (result error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	flags := flag.NewFlagSet("morphnet-server", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dashboardListen := flags.String("dashboard-listen", ":8444", "dashboard HTTPS listen address (empty disables dashboard)")
	configureOnly := flags.Bool("configure-network", false, "save explicit network overrides without starting the server")
	resetPassword := flags.Bool("reset-admin-password", false, "generate a new admin password, print it locally, and exit")
	overrideSettings := flags.Bool("override-settings", false, "explicitly replace persisted network settings with supplied network flags")
	routing := flags.Bool("routing", false, "enable Linux TUN and scoped IPv4 NAT (requires root and forwarding)")
	egress := flags.String("egress", "", "server internet egress interface (required with --routing)")
	cleanup := flags.Bool("cleanup-routing", false, "recover owned Linux network resources and exit")
	writeConnection := flags.Bool("write-connection-file", false, "write the private connection string to state-dir/connection.txt instead of stdout")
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
	if *stateDir == "" {
		directory, err := os.UserConfigDir()
		if err != nil {
			return fmt.Errorf("cannot determine state directory; use --state-dir")
		}
		*stateDir = filepath.Join(directory, "MorphNet", "server")
	}

	identity, err := control.LoadIdentity(*stateDir)
	if err != nil {
		return err
	}
	state, err := serverstate.Open(*stateDir)
	if err != nil {
		return err
	}
	defer state.Close()
	if err = state.Bootstrap(); err != nil {
		return err
	}
	if *resetPassword {
		password := serverstate.Secret()
		if err = state.ResetPassword(password); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Username: admin\nPassword:", password)
		return nil
	}
	initial := serverstate.Network{Listen: *listen, Advertise: *advertise, UDPListen: *udpListen, UDPAdvertise: *udpAdvertise, DashboardListen: *dashboardListen, Egress: *egress, Routing: *routing}

	if initial.UDPAdvertise == "" {
		initial.UDPAdvertise = initial.Advertise
	}
	if err = state.Seed(identity.Token, serverstate.Settings{Name: identity.Name, Network: initial}); err != nil {
		return err
	}
	settings, err := state.LoadSettings()
	if err != nil {
		return err
	}
	if *overrideSettings {
		flags.Visit(func(f *flag.Flag) {
			switch f.Name {
			case "listen":
				settings.Network.Listen = *listen
			case "advertise":
				settings.Network.Advertise = *advertise
			case "udp-listen":
				settings.Network.UDPListen = *udpListen
			case "udp-advertise":
				settings.Network.UDPAdvertise = *udpAdvertise
			case "dashboard-listen":
				settings.Network.DashboardListen = *dashboardListen
			case "egress":
				settings.Network.Egress = *egress
			case "routing":
				settings.Network.Routing = *routing
			}
		})
		settings.Pending = nil
		settings.Previous = nil
		settings.Applying = false
		if err = settings.Network.Validate(); err != nil {
			return err
		}
		if err = state.SaveSettings(settings); err != nil {
			return err
		}
	}
	if *configureOnly {
		if !*overrideSettings {
			return errors.New("--configure-network requires --override-settings")
		}
		return settings.Network.Validate()
	}
	*listen = settings.Network.Listen
	*advertise = settings.Network.Advertise
	*udpListen = settings.Network.UDPListen
	*udpAdvertise = settings.Network.UDPAdvertise
	*dashboardListen = settings.Network.DashboardListen
	*egress = settings.Network.Egress
	*routing = settings.Network.Routing
	defer func() {
		if result != nil && !errors.Is(result, errRestart) && settings.Applying && settings.Previous != nil {
			settings.Network = *settings.Previous
			settings.Previous = nil
			settings.Applying = false
			settings.Pending = nil
			if e := state.SaveSettings(settings); e == nil {
				_ = state.Event("routing", "Candidate configuration failed; previous configuration restored", "")
				fmt.Fprintln(stderr, "Network configuration failed; restoring previous settings.")
				result = errRestart
			}
		}
	}()
	if err = state.RecoverSessions(); err != nil {
		return err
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
	profile, err := identity.Profile(endpoint)
	if err != nil {
		return fmt.Errorf("invalid advertised endpoint")
	}
	invitation, err := connection.Encode(profile)
	if err != nil {
		return err
	}

	var dashboardListener net.Listener
	var dashboardCertificate tls.Certificate
	if *dashboardListen != "" {
		dashboardListener, err = net.Listen("tcp", *dashboardListen)
		if err != nil {
			return fmt.Errorf("cannot open dashboard listen address")
		}
		defer dashboardListener.Close()
		host, _, _ := net.SplitHostPort(endpoint)
		dashboardCertificate, err = dashboard.Certificate(*stateDir, host)
		if err != nil {
			return fmt.Errorf("cannot prepare dashboard certificate")
		}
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
	if _, port, _ := net.SplitHostPort(settings.Network.Listen); port != "0" {
		settings.Network.Advertise = endpoint
		settings.Network.UDPListen = *udpListen
		settings.Network.UDPAdvertise = *udpAdvertise
		if err = state.SaveSettings(settings); err != nil {
			return err
		}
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
	server.SetState(state)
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

	var restarting atomic.Bool
	var dashDone chan error
	if dashboardListener != nil {
		d := dashboard.New(state, server, profile, buildVersion, func() { restarting.Store(true); cancel() })
		dashDone = make(chan error, 1)
		go func() {
			err := dashboard.Serve(ctx, dashboardListener, dashboardCertificate, d.Handler())
			dashDone <- err
			if err != nil {
				cancel()
			}
		}()
		collected := make(chan struct{})
		go func() { defer close(collected); d.Collect(ctx) }()
		defer func() {
			cancel()
			<-collected
			if err := <-dashDone; result == nil && err != nil {
				result = err
			}
		}()
		fmt.Fprintln(stderr, "MorphNet dashboard HTTPS listening on", dashboardListener.Addr())
	}

	runtime := map[string]any{"endpoint": endpoint, "controlListen": listener.Addr().String(), "routing": *routing, "dashboardListen": "", "dashboardFingerprint": ""}
	if dashboardListener != nil {
		fp := sha256.Sum256(dashboardCertificate.Certificate[0])
		runtime["dashboardListen"] = dashboardListener.Addr().String()
		runtime["dashboardFingerprint"] = hex.EncodeToString(fp[:])
	}
	metadata, _ := json.Marshal(runtime)
	if err = writePrivateFile(*stateDir, "server-runtime.json", string(metadata)); err != nil {
		return err
	}
	if settings.Applying {
		settings.Applying = false
		settings.Previous = nil
		if err = state.SaveSettings(settings); err != nil {
			return err
		}
		_ = state.Event("routing", "Network configuration applied; local listeners and routing ready", "")
	}
	_ = state.Event("server", "Server started", "")
	if *writeConnection {
		if err := writeConnectionFile(*stateDir, invitation); err != nil {
			return err
		}
	} else {
		fmt.Fprintln(stdout, invitation)
	}
	err = server.Serve(ctx, listener)
	if restarting.Load() {
		return errRestart
	}
	return err
}

// writeConnectionFile publishes credentials only after routing setup succeeds.
// The private state directory already exists; atomic replacement preserves the
// previous complete file on failure and avoids following an output symlink.
func writeConnectionFile(directory, invitation string) error {
	return writePrivateFile(directory, "connection.txt", invitation+"\n")
}
func writePrivateFile(directory, name, value string) error {
	file, err := os.CreateTemp(directory, ".connection-*")
	if err != nil {
		return fmt.Errorf("cannot create private connection file")
	}
	temporary := file.Name()
	defer os.Remove(temporary)
	if _, err = file.WriteString(value); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		return fmt.Errorf("cannot write private connection file")
	}
	if os.Rename(temporary, filepath.Join(directory, name)) != nil {
		return fmt.Errorf("cannot publish private connection file")
	}
	return nil
}

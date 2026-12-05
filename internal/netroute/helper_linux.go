//go:build linux

package netroute

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

func peerUID(c net.Conn) (uint32, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return 0, ErrHelper
	}
	raw, e := u.SyscallConn()
	if e != nil {
		return 0, e
	}
	var cred *unix.Ucred
	var ce error
	e = raw.Control(func(fd uintptr) { cred, ce = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) })
	if e != nil || ce != nil || cred == nil {
		return 0, ErrHelper
	}
	return cred.Uid, nil
}
func rootPeer(c net.Conn) bool { u, e := peerUID(c); return e == nil && u == 0 }

// RunHelper is a root-only, single-user service. Socket directory and recovery
// journal are never writable by its authorized user. Authorization is enforced
// both by socket mode and SO_PEERCRED; there are no executable/path RPC fields.
func RunHelper(ctx context.Context, uid int, cleanupOnly bool) error {
	if os.Geteuid() != 0 || uid <= 0 || uint64(uid) >= 1<<32-1 {
		return errors.New("helper requires root and an explicit non-root --uid")
	}
	lock, e := lockRuntime("/run/morphnet", "client")
	if e != nil {
		return e
	}
	defer lock.Close()
	path := "/run/morphnet/client.json"
	r := systemRunner{}
	if e = recoverTransaction(r, path); e != nil {
		return e
	}
	if cleanupOnly {
		return nil
	}
	resolvedPath, err := filepath.EvalSymlinks("/etc/resolv.conf")
	if err != nil || resolvedPath != "/run/systemd/resolve/stub-resolv.conf" {
		return errors.New("helper requires systemd-resolved stub mode: /etc/resolv.conf must link to /run/systemd/resolve/stub-resolv.conf")
	}
	// Keep the journal private while permitting traversal to the user-owned socket.
	if e = os.Chmod("/run/morphnet", 0711); e != nil {
		return e
	}
	socket := SocketPath
	if st, e := os.Lstat(socket); e == nil {
		if st.Mode()&os.ModeSocket == 0 {
			return ErrSetup
		}
		if e = os.Remove(socket); e != nil {
			return e
		}
	}
	listener, e := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if e != nil {
		return ErrSetup
	}
	defer listener.Close()
	// Secure the socket while it is still root-owned. The service deliberately
	// lacks CAP_FOWNER, so chmod after chown would fail with EPERM.
	if err := os.Chmod(socket, 0600); err != nil {
		return fmt.Errorf("cannot secure helper socket permissions: %w", err)
	}
	if err := os.Chown(socket, uid, -1); err != nil {
		return fmt.Errorf("cannot authorize helper socket user: %w", err)
	}
	go func() { <-ctx.Done(); listener.Close() }()
	var wg sync.WaitGroup
	defer wg.Wait()
	// Only one client may own system routing. A short wait permits reconnects
	// after the previous authenticated connection has finished cleanup.
	fatal := make(chan error, 1)
	busy := make(chan struct{}, 1)
	for {
		c, e := listener.AcceptUnix()
		if e != nil {
			if ctx.Err() != nil {
				return nil
			}
			select {
			case err := <-fatal:
				return err
			default:
				return ErrHelper
			}
		}
		id, e := peerUID(c)
		if e != nil || id != uint32(uid) {
			c.Close()
			continue
		}
		select {
		case busy <- struct{}{}:
		case <-ctx.Done():
			c.Close()
			return nil
		case <-time.After(30 * time.Second):
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-busy }()
			if err := serveHelper(ctx, c, r, filepath.Clean(path)); err != nil {
				fatal <- err
				listener.Close()
			}
		}()
	}
}
func serveHelper(parent context.Context, c net.Conn, r runner, path string) (result error) {
	defer c.Close()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	b, e := readFrame(c, 4096)
	if e != nil {
		return
	}
	req, e := decodeRequest(b)
	if e != nil {
		return
	}
	if err := recoverTransaction(r, path); err != nil {
		_ = writeFrame(c, []byte("recovery failed"))
		return err
	}
	setupCtx, stopSetup := context.WithTimeout(ctx, 20*time.Second)
	defer stopSetup()
	setupRunner := r
	if _, ok := r.(systemRunner); ok {
		setupRunner = systemRunner{ctx: setupCtx}
	}
	// Observe socket hangup without consuming the packet stream. Cancellation
	// must interrupt setup subprocesses as well as the active bridge.
	watchDone := make(chan struct{})
	defer close(watchDone)
	go func() {
		tick := time.NewTicker(50 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-watchDone:
				return
			case <-setupCtx.Done():
				return
			case <-tick.C:
				u, ok := c.(*net.UnixConn)
				if !ok {
					continue
				}
				raw, e := u.SyscallConn()
				if e != nil {
					stopSetup()
					return
				}
				disconnected := false
				if raw.Control(func(fd uintptr) {
					p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLRDHUP}}
					if _, e := unix.Poll(p, 0); e == nil {
						disconnected = p[0].Revents&(unix.POLLRDHUP|unix.POLLHUP|unix.POLLERR) != 0
					}
				}) != nil {
					disconnected = true
				}
				if disconnected {
					stopSetup()
					return
				}
			}
		}
	}()
	t := &transaction{r: r, setup: setupRunner, path: path}
	baseline, e := mainRoutes(setupRunner)
	if e != nil {
		return
	}
	tun, _, e := configureClient(setupRunner, t, req)
	if e != nil {
		fmt.Fprintln(os.Stderr, "MorphNet routing:", e)
		_ = writeFrame(c, []byte("setup failed"))
		return recoverTransaction(r, path)
	}
	stopSetup()
	defer tun.Close()
	defer func() {
		if err := t.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			result = err
		}
	}()
	c.SetDeadline(time.Time{})
	if writeFrame(c, []byte("ready")) != nil {
		return
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	// Reverse defer order: close blocking I/O before joining packet workers.
	defer func() { cancel(); c.Close(); tun.Close() }()
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer cancel()
		buf := make([]byte, MTU+1)
		for {
			n, e := tun.Read(buf)
			if e != nil {
				return
			}
			if n <= MTU && writeFrame(c, buf[:n]) != nil {
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		defer cancel()
		for {
			p, e := readFrame(c, MTU)
			if e != nil {
				return
			}
			dst, valid := destination(p)
			if !valid || dst != netip.MustParseAddr(req.IPv4) {
				continue
			}
			if _, e = tun.Write(p); e != nil {
				return
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			current, e := mainRoutes(r)
			// Main-table changes require reconnection; never silently roam outside the tunnel.
			if e != nil || current != baseline {
				return
			}
		}
	}
}

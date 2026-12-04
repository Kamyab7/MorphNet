//go:build linux

package netroute

import (
	"os"

	"golang.org/x/sys/unix"
)

// Nonpersistent TUN: the kernel removes the link and its routes when our last
// descriptor closes, including SIGKILL. Never transfer this descriptor to the UI.
func openTUN(name string) (*os.File, error) {
	fd, e := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if e != nil {
		return nil, ErrSetup
	}
	req, e := unix.NewIfreq(name)
	if e != nil {
		unix.Close(fd)
		return nil, ErrSetup
	}
	req.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI | unix.IFF_TUN_EXCL)
	if unix.IoctlIfreq(fd, unix.TUNSETIFF, req) != nil {
		unix.Close(fd)
		return nil, ErrSetup
	}
	return os.NewFile(uintptr(fd), "morphnet-tun"), nil
}

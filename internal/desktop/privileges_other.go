//go:build !windows

package desktop

import (
	"errors"
	"os"
)

func checkDesktopPrivileges() error {
	if os.Geteuid() == 0 {
		return errors.New("run the desktop as your normal user; install the privileged helper separately")
	}
	return nil
}

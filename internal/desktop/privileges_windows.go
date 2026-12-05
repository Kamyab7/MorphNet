package desktop

import (
	"errors"
	"golang.org/x/sys/windows"
)

func checkDesktopPrivileges() error {
	if windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("run MorphNet as your normal user, without administrator elevation")
	}
	return nil
}

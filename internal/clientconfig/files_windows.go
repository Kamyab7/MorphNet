package clientconfig

import (
	"github.com/Kamyab7/MorphNet/internal/winutil"
	"golang.org/x/sys/windows"
	"os"
)

func profileACL() (string, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", err
	}
	return "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;" + user.User.Sid.String() + ")", nil
}
func secureDirectory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return secureFile(path)
}
func secureFile(path string) error {
	acl, err := profileACL()
	if err != nil {
		return err
	}
	return winutil.Protect(path, acl)
}
func replaceConfig(from, to string) error { return winutil.Replace(from, to) }

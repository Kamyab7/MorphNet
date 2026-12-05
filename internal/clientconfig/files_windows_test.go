package clientconfig

import (
	"golang.org/x/sys/windows"
	"strings"
	"testing"
)

func TestWindowsProfilesArePrivate(t *testing.T) {
	isolateConfigs(t)
	store := &Store{}
	if _, err := store.Save("VPN", "", invitation(t, "vpn.example.com:8443")); err != nil {
		t.Fatal(err)
	}
	path, err := configPath()
	if err != nil {
		t.Fatal(err)
	}
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	acl := sd.String()
	if !strings.Contains(acl, user.User.Sid.String()) || strings.Contains(acl, ";;;WD)") || strings.Contains(acl, ";;;BU)") || strings.Contains(acl, ";;;BA)") {
		t.Fatalf("unexpected profile ACL: %s", acl)
	}
}

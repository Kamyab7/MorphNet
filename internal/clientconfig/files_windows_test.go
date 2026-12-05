package clientconfig

import (
	"golang.org/x/sys/windows"
	"testing"
	"unsafe"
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
	// Compare binary SIDs: Windows may serialize the current account as an
	// SDDL alias such as LA instead of its numeric SID.
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if acl == nil || acl.AceCount != 2 {
		t.Fatalf("unexpected profile ACL: %s", sd.String())
	}
	seenUser, seenSystem := false, false
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			t.Fatal(err)
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE || ace.Mask != 0x1f01ff {
			t.Fatalf("unexpected profile access: %s", sd.String())
		}
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if sid.Equals(user.User.Sid) {
			seenUser = true
		} else if sid.IsWellKnown(windows.WinLocalSystemSid) {
			seenSystem = true
		} else {
			t.Fatalf("unexpected profile trustee: %s", sid.String())
		}
	}
	if !seenUser || !seenSystem {
		t.Fatalf("missing profile trustee: %s", sd.String())
	}
}

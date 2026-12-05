package netroute

import (
	"context"
	"net"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

func pipePeerSID(c net.Conn, server bool) (string, error) {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return "", ErrHelper
	}
	var pid uint32
	var err error
	if server {
		err = windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &pid)
	} else {
		err = windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid)
	}
	if err != nil {
		return "", err
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(process)
	var token windows.Token
	if err = windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return "", err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return "", err
	}
	return user.User.Sid.String(), nil
}

func dialHelper(ctx context.Context) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	c, err := winio.DialPipeAccess(ctx, PipePath, 0x12019b)
	if err != nil {
		return nil, err
	}
	if !registeredHelper(c) {
		c.Close()
		return nil, ErrHelper
	}
	return c, nil
}

func validDesktopSID(value string) bool {
	sid, err := windows.StringToSid(value)
	// Account SIDs only; never authorize Everyone, SYSTEM, or an administrative group.
	return err == nil && sid.String() == value && sid.IdentifierAuthority() == windows.SECURITY_NT_AUTHORITY && sid.SubAuthorityCount() == 5 && sid.SubAuthority(0) == 21
}

func listenWindowsHelper(sid string) (net.Listener, error) {
	if !validDesktopSID(sid) {
		return nil, ErrHelper
	}
	// 0x12019b grants pipe read/write but excludes FILE_CREATE_PIPE_INSTANCE (4).
	// go-winio reserves the first instance and sets FILE_PIPE_REJECT_REMOTE_CLIENTS.
	return winio.ListenPipe(PipePath, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;0x12019b;;;" + sid + ")", InputBufferSize: 65536, OutputBufferSize: 65536})
}

// Querying a SYSTEM process token may require elevation. SCM status/config are
// readable by ordinary users and bind the pipe to the installed LocalSystem service.
func registeredHelper(c net.Conn) bool {
	f, ok := c.(interface{ Fd() uintptr })
	if !ok {
		return false
	}
	var pid uint32
	if windows.GetNamedPipeServerProcessId(windows.Handle(f.Fd()), &pid) != nil || pid == 0 {
		return false
	}
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(manager)
	handle, err := windows.OpenService(manager, windows.StringToUTF16Ptr(WindowsServiceName), windows.SERVICE_QUERY_STATUS|windows.SERVICE_QUERY_CONFIG)
	if err != nil {
		return false
	}
	service := &mgr.Service{Name: WindowsServiceName, Handle: handle}
	defer service.Close()
	status, err := service.Query()
	if err != nil || status.State != svc.Running || status.ProcessId != pid {
		return false
	}
	config, err := service.Config()
	return err == nil && config.ServiceStartName == "LocalSystem"
}

// morphnet-helper is a LocalSystem service installed in protected Program Files.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Kamyab7/MorphNet/internal/netroute"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

type helperService struct{ sid string }

func (h helperService) Execute(_ []string, requests <-chan svc.ChangeRequest, status chan<- svc.Status) (bool, uint32) {
	status <- svc.Status{State: svc.StartPending, WaitHint: 30000}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	power := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- netroute.RunWindowsHelper(ctx, h.sid, false, func() {
			status <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown | svc.AcceptPowerEvent}
		}, power)
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				return false, 1
			}
			return false, 0
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				status <- request.CurrentStatus
			case svc.PowerEvent:
				// Disconnect on suspend while keeping the helper available.
				if request.EventType == 4 {
					select {
					case power <- struct{}{}:
					default:
					}
				}
			case svc.Stop, svc.Shutdown:
				status <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
			}
		}
	}
}

func install(sid string) error {
	// Validate through SID parsing before storing service arguments.
	parsed, err := windows.StringToSid(sid)
	if err != nil || parsed.String() != sid || parsed.IdentifierAuthority() != windows.SECURITY_NT_AUTHORITY || parsed.SubAuthorityCount() != 5 || parsed.SubAuthority(0) != 21 {
		return errors.New("--sid requires a desktop account SID")
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	config := mgr.Config{DisplayName: "MorphNet Helper", Description: "Privileged MorphNet tunnel, routing and DNS helper", StartType: mgr.StartAutomatic, ServiceStartName: "LocalSystem", Dependencies: []string{"BFE", "Tcpip"}, SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED}
	s, err := m.OpenService(netroute.WindowsServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		s, err = m.CreateService(netroute.WindowsServiceName, executable, config, "--sid", sid)
	} else if err == nil {
		current, e := s.Query()
		if e != nil {
			s.Close()
			return e
		}
		if current.State != svc.Stopped {
			s.Close()
			return errors.New("stop MorphNet Helper before upgrading")
		}
		config.BinaryPathName = windows.ComposeCommandLine([]string{executable, "--sid", sid})
		err = s.UpdateConfig(config)
	}
	if err != nil {
		return err
	}
	defer s.Close()
	if err = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}, {Type: mgr.ServiceRestart, Delay: 30 * time.Second}}, 60); err != nil {
		return err
	}
	if err = s.SetRecoveryActionsOnNonCrashFailures(true); err != nil {
		return err
	}
	return nil
}
func uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(netroute.WindowsServiceName)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer s.Close()
	state, err := s.Query()
	if err != nil {
		return err
	}
	if state.State != svc.Stopped {
		return errors.New("stop MorphNet Helper before uninstalling")
	}
	return s.Delete()
}
func main() {
	sid := flag.String("sid", "", "authorized desktop account SID")
	add := flag.Bool("install", false, "install/update the LocalSystem service (administrator)")
	remove := flag.Bool("uninstall", false, "remove the stopped service (administrator)")
	cleanup := flag.Bool("cleanup", false, "recover owned networking and exit (administrator)")
	elevated := flag.Bool("is-elevated", false, "exit successfully only for an elevated process")
	printSID := flag.Bool("print-sid", false, "print the initiating account SID without elevation")
	flag.Parse()
	if flag.NArg() != 0 {
		os.Exit(2)
	}
	var err error
	switch {
	case *elevated:
		if !windows.GetCurrentProcessToken().IsElevated() {
			os.Exit(1)
		}
	case *printSID:
		var user *windows.Tokenuser
		user, err = windows.GetCurrentProcessToken().GetTokenUser()
		if err == nil {
			fmt.Println(user.User.Sid.String())
		}
	case *add:
		err = install(*sid)
	case *remove:
		err = uninstall()
	case *cleanup:
		err = netroute.RunWindowsHelper(context.Background(), "", true, nil, nil)
	default:
		var service bool
		service, err = svc.IsWindowsService()
		if err == nil && !service {
			err = errors.New("start MorphNet Helper through Windows Services")
		}
		if err == nil {
			err = svc.Run(netroute.WindowsServiceName, helperService{sid: *sid})
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

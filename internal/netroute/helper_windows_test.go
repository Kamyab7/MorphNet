package netroute

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

type setupFixture struct {
	fail    string
	called  []string
	cancel  context.CancelFunc
	cleanup error
}

func (f *setupFixture) step(name string) error {
	f.called = append(f.called, name)
	if f.fail == name {
		if f.cancel != nil {
			f.cancel()
			return nil
		}
		return errors.New(name)
	}
	return nil
}
func (f *setupFixture) Prepare() error   { return f.step("prepare") }
func (f *setupFixture) Adapter() error   { return f.step("adapter") }
func (f *setupFixture) Endpoints() error { return f.step("endpoints") }
func (f *setupFixture) Address() error   { return f.step("address") }
func (f *setupFixture) Firewall() error  { return f.step("firewall") }
func (f *setupFixture) DNS() error       { return f.step("dns") }
func (f *setupFixture) Routes() error    { return f.step("routes") }
func (f *setupFixture) Close() error     { f.called = append(f.called, "cleanup"); return f.cleanup }

func TestWindowsSetupRollbackAndCancellation(t *testing.T) {
	stages := []string{"prepare", "adapter", "endpoints", "address", "firewall", "dns", "routes"}
	for i, stage := range stages {
		for _, cancellation := range []bool{false, true} {
			t.Run(stage+map[bool]string{true: "/cancel", false: "/failure"}[cancellation], func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				fixture := &setupFixture{fail: stage}
				if cancellation {
					fixture.cancel = cancel
				}
				if configureWindows(ctx, fixture) == nil {
					t.Fatal("setup unexpectedly succeeded")
				}
				want := append(append([]string(nil), stages[:i+1]...), "cleanup")
				if !reflect.DeepEqual(fixture.called, want) {
					t.Fatalf("steps %v, want %v", fixture.called, want)
				}
			})
		}
	}
	cleanup := errors.New("cleanup failed")
	f := &setupFixture{fail: "dns", cleanup: cleanup}
	if !errors.Is(configureWindows(context.Background(), f), cleanup) {
		t.Fatal("cleanup failure was hidden")
	}
}
func TestWindowsSIDValidation(t *testing.T) {
	for _, sid := range []string{"", "WD", "S-1-1-0", "S-1-5-18", "S-1-5-32-544", "S-1-5-21-1-2-3-4)(A;;GA;;;WD)"} {
		if ValidWindowsDesktopSID(sid) {
			t.Fatalf("accepted unauthorized SID %q", sid)
		}
	}
	if !ValidWindowsDesktopSID("S-1-5-21-1-2-3-1001") {
		t.Fatal("account SID rejected")
	}
}
func TestWindowsPipeSecurity(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	if !ValidWindowsDesktopSID(sid) {
		t.Skip("runner does not use a local/domain account SID")
	}
	listener, err := listenWindowsHelper(sid)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if second, err := listenWindowsHelper(sid); err == nil {
		second.Close()
		t.Fatal("second pipe owner accepted")
	}
	// The real helper accepts connections as SYSTEM. To test spoof rejection
	// without elevated test credentials, use a separate user-owned fake server.
	listener.Close()
	listener, err = winio.ListenPipe(PipePath, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peer := make(chan string, 1)
	go func() {
		c, e := listener.Accept()
		if e != nil {
			peer <- ""
			return
		}
		defer c.Close()
		got, _ := pipePeerSID(c, false)
		peer <- got
	}()
	// dialHelper must reject a fake helper running as this unprivileged user.
	if c, err := dialHelper(context.Background()); err == nil {
		c.Close()
		t.Fatal("non-SYSTEM helper accepted")
	}
	select {
	case got := <-peer:
		if got != sid {
			t.Fatalf("peer SID %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pipe handshake timed out")
	}
}
func TestWindowsHelperRejectsMalformedRequest(t *testing.T) {
	for _, payload := range []string{`{"command":"cmd.exe"}`, `null`, `{} {}`} {
		a, b := net.Pipe()
		done := make(chan error, 1)
		go func() { done <- serveWindowsHelper(context.Background(), a, "") }()
		if err := writeFrame(b, []byte(payload)); err != nil {
			t.Fatal(err)
		}
		b.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("malformed request was not rejected")
		}
	}
}

func TestWindowsRecoveryJournal(t *testing.T) {
	valid := []byte(`{"version":1,"routes":[{"interface":"{684d4e54-6d6f-7270-8910-4d6f72706831}","destination":"192.0.2.1/32","nextHop":"192.0.2.254","metric":0}]}`)
	j, err := decodeWindowsJournal(valid)
	if err != nil {
		t.Fatal(err)
	}
	if len(j.Routes) != 1 {
		t.Fatal("route missing")
	}
	for _, data := range [][]byte{[]byte(`null`), []byte(`{"version":2}`), []byte(`{"version":1,"command":"cmd"}`), append(append([]byte(nil), valid...), []byte(` {}`)...)} {
		if _, err := decodeWindowsJournal(data); err == nil {
			t.Fatalf("accepted corrupt recovery data %q", data)
		}
	}
	j.Routes = append(j.Routes, j.Routes[0])
	calls := 0
	failure := errors.New("route changed")
	err = recoverWindowsRoutes(j, func(windowsRoute) error {
		calls++
		if calls == 1 {
			return failure
		}
		return nil
	})
	if calls != 2 || !errors.Is(err, failure) {
		t.Fatal("recovery did not attempt all undos or hid an error")
	}
}

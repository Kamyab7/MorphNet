//go:build linux

package netroute

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vishvananda/netlink"
)

type fakeRunner struct {
	commands []command
	fail     int
	existing map[string]bool
}

func (f *fakeRunner) Run(c command) ([]byte, error) {
	f.commands = append(f.commands, c)
	if len(f.commands) == f.fail {
		return nil, errors.New("injected failure")
	}
	return nil, nil
}
func TestJournalFailureAndRepeatedCleanup(t *testing.T) {
	for fail := 1; fail <= 4; fail++ {
		r := &fakeRunner{fail: fail}
		p := filepath.Join(t.TempDir(), "state.json")
		tx := &transaction{r: r, path: p}
		for i := 0; i < 4; i++ {
			if tx.apply(cmd("ip", "add"), cmd("ip", "del")) != nil {
				break
			}
		}
		r.fail = 0
		if e := recoverTransaction(r, p); e != nil {
			t.Fatal(e)
		}
		n := len(r.commands)
		if e := recoverTransaction(r, p); e != nil || len(r.commands) != n {
			t.Fatal("recovery is not idempotent", e)
		}
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatal("journal not removed")
		}
	}
}
func TestCleanupFailureRetainsJournal(t *testing.T) {
	r := &fakeRunner{}
	p := filepath.Join(t.TempDir(), "state.json")
	tx := &transaction{r: r, path: p}
	if e := tx.apply(cmd("ip", "add"), cmd("ip", "del")); e != nil {
		t.Fatal(e)
	}
	r.fail = 2
	if tx.Close() == nil {
		t.Fatal("cleanup failure hidden")
	}
	if _, e := os.Stat(p); e != nil {
		t.Fatal("lost journal")
	}
	r.fail = 0
	if e := recoverTransaction(r, p); e != nil {
		t.Fatal(e)
	}
}
func TestRollbackReverseOrder(t *testing.T) {
	r := &fakeRunner{}
	tx := &transaction{r: r}
	for _, name := range []string{"endpoint", "guard", "rule", "dns"} {
		if e := tx.apply(cmd("ip", name), cmd("ip", "undo-"+name)); e != nil {
			t.Fatal(e)
		}
	}
	if e := tx.Close(); e != nil {
		t.Fatal(e)
	}
	want := []string{"undo-dns", "undo-rule", "undo-guard", "undo-endpoint"}
	for i, c := range r.commands[4:] {
		if c.Args[0] != want[i] {
			t.Fatal(r.commands)
		}
	}
	n := len(r.commands)
	tx.Close()
	if len(r.commands) != n {
		t.Fatal("repeated cleanup mutated networking")
	}
}
func TestNoShellInRunner(t *testing.T) {
	if _, e := (systemRunner{}).Run(cmd("sh", "-c", "true")); e == nil {
		t.Fatal("arbitrary tool accepted")
	}
}
func TestHelperRejectsUnauthorizedMode(t *testing.T) {
	if RunHelper(context.Background(), 0, false) == nil {
		t.Fatal("root authorization accepted")
	}
}
func TestPeerCredentials(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	l, e := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		c, e := l.AcceptUnix()
		if e == nil {
			defer c.Close()
			uid, ce := peerUID(c)
			if ce != nil {
				e = ce
			} else if uid != uint32(os.Getuid()) {
				e = errors.New("wrong peer UID")
			}
		}
		done <- e
	}()
	c, e := net.Dial("unix", path)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if rootPeer(c) != (os.Geteuid() == 0) {
		t.Fatal("helper server credential validation failed")
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
func TestJournalRecordsNoCredentials(t *testing.T) {
	r := &fakeRunner{}
	tx := &transaction{r: r, path: filepath.Join(t.TempDir(), "j")}
	tx.apply(cmd("nft", "-f", "-"), cmd("nft", "delete", "table", "inet", clientTable))
	b, e := os.ReadFile(tx.path)
	if e != nil || strings.Contains(string(b), "key") {
		t.Fatal(e)
	}
	var got []command
	if json.Unmarshal(b, &got) != nil || !reflect.DeepEqual(got, tx.Undo) {
		t.Fatal("journal mismatch")
	}
}

func TestConntrackOwnershipFilter(t *testing.T) {
	owned := &netlink.ConntrackFlow{Mark: conntrackMark, Forward: netlink.IPTuple{SrcIP: net.ParseIP("10.89.0.2")}}
	f := ownedFlows{netip.MustParseAddr("10.89.0.2")}
	if !f.MatchConntrackFlow(owned) {
		t.Fatal("owned flow not matched")
	}
	owned.Mark = 0
	if f.MatchConntrackFlow(owned) {
		t.Fatal("unrelated conntrack flow matched")
	}
	owned.Mark = conntrackMark
	owned.Forward.SrcIP = net.ParseIP("192.0.2.2")
	if f.MatchConntrackFlow(owned) {
		t.Fatal("outside-pool flow matched")
	}
}

type collisionRunner struct{ commands []command }

func (r *collisionRunner) Run(c command) ([]byte, error) {
	r.commands = append(r.commands, c)
	return []byte("RTNETLINK answers: File exists"), errors.New("exists")
}
func TestFailedExclusiveCreationDoesNotDeleteExistingResource(t *testing.T) {
	r := &collisionRunner{}
	tx := &transaction{r: r, path: filepath.Join(t.TempDir(), "journal")}
	if tx.apply(cmd("ip", "route", "add"), cmd("ip", "route", "del")) == nil {
		t.Fatal("collision accepted")
	}
	if e := tx.Close(); e != nil {
		t.Fatal(e)
	}
	if len(r.commands) != 1 {
		t.Fatal("deleted a resource we did not create")
	}
}

func TestCanceledSetupStillRunsCleanup(t *testing.T) {
	setup := &fakeRunner{fail: 1}
	cleanup := &fakeRunner{}
	tx := &transaction{r: cleanup, setup: setup}
	if tx.apply(cmd("ip", "add"), cmd("ip", "del")) == nil {
		t.Fatal("setup unexpectedly succeeded")
	}
	if e := tx.Close(); e != nil {
		t.Fatal(e)
	}
	if len(cleanup.commands) != 1 || cleanup.commands[0].Args[0] != "del" {
		t.Fatal("cleanup used canceled setup runner")
	}
}

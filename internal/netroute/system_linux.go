//go:build linux

package netroute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

type command struct {
	Tool  string
	Args  []string
	Input string `json:",omitempty"`
}

func cmd(tool string, args ...string) command { return command{Tool: tool, Args: args} }

type runner interface{ Run(command) ([]byte, error) }
type systemRunner struct{ ctx context.Context }

func (r systemRunner) Run(c command) ([]byte, error) {
	paths := map[string]string{"ip": "/usr/sbin/ip", "nft": "/usr/sbin/nft", "resolvectl": "/usr/bin/resolvectl"}
	path := paths[c.Tool]
	if path == "" {
		return nil, ErrSetup
	}
	// ip is installed in /usr/bin on some distributions. Only trusted absolute paths.
	if _, e := os.Stat(path); e != nil && c.Tool == "ip" {
		path = "/usr/bin/ip"
	}
	parent := r.ctx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	cproc := exec.CommandContext(ctx, path, c.Args...)
	cproc.Env = []string{"PATH=/usr/sbin:/usr/bin", "LC_ALL=C"}
	cproc.Stdin = strings.NewReader(c.Input)
	return cproc.CombinedOutput()
}

type transaction struct {
	r     runner
	setup runner
	path  string
	Undo  []command
	mu    sync.Mutex
}

func (t *transaction) save() error {
	if t.path == "" {
		return nil
	}
	b, e := json.Marshal(t.Undo)
	if e != nil {
		return e
	}
	f, e := os.OpenFile(t.path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(t.path+".tmp", t.path); e != nil {
		return e
	}
	d, e := os.Open(filepath.Dir(t.path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func (t *transaction) apply(do, undo command) error {
	// Persist before the atomic mutation so a crash cannot leave untracked state.
	t.Undo = append(t.Undo, undo)
	if e := t.save(); e != nil {
		t.Undo = t.Undo[:len(t.Undo)-1]
		return ErrSetup
	}
	r := t.r
	if t.setup != nil {
		r = t.setup
	}
	if output, e := r.Run(do); e != nil {
		// Exclusive add/create operations are atomic. An EEXIST refusal means
		// this operation did not own the preexisting resource; never delete it.
		if strings.Contains(string(output), "File exists") {
			t.Undo = t.Undo[:len(t.Undo)-1]
			_ = t.save()
		}
		return fmt.Errorf("%w (%s)", ErrSetup, do.Tool)
	}
	return nil
}
func absent(b []byte) bool {
	s := string(b)
	return strings.Contains(s, "No such file") || strings.Contains(s, "No such process") || strings.Contains(s, "Cannot find device") || strings.Contains(s, "does not exist") || strings.Contains(s, "No such device")
}
func (t *transaction) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	failed := []command{}
	for i := len(t.Undo) - 1; i >= 0; i-- {
		c := t.Undo[i]
		if c.Tool == "" {
			continue
		}
		if b, e := t.r.Run(c); e != nil && !absent(b) {
			failed = append([]command{c}, failed...)
		}
	}
	t.Undo = failed
	if len(failed) > 0 {
		_ = t.save()
		return errors.New("MorphNet cleanup incomplete; restart the helper/server to recover its journal")
	}
	if t.path != "" {
		if e := os.Remove(t.path); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	return nil
}
func recoverTransaction(r runner, path string) error {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return ErrSetup
	}
	t := &transaction{r: r, path: path}
	if json.Unmarshal(b, &t.Undo) != nil {
		return errors.New("invalid root-owned MorphNet recovery journal")
	}
	return t.Close()
}
func lockRuntime(dir, name string) (*os.File, error) {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, ErrSetup
	}
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 {
		return nil, ErrSetup
	}
	// os.FileInfo.Sys uses syscall.Stat_t; ownership is checked with unix.Stat.
	var s unix.Stat_t
	if unix.Lstat(dir, &s) != nil || s.Uid != uint32(os.Geteuid()) {
		return nil, ErrSetup
	}
	f, e := os.OpenFile(filepath.Join(dir, name+".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, ErrSetup
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("MorphNet networking is already in use")
	}
	return f, nil
}
func ensureFree(r runner, name, table string, prefs ...string) error {
	if _, e := r.Run(cmd("ip", "link", "show", "dev", name)); e == nil {
		return errors.New("reserved MorphNet interface already exists")
	}
	if _, e := r.Run(cmd("nft", "list", "table", "inet", table)); e == nil {
		return errors.New("reserved MorphNet firewall table already exists")
	}
	if len(prefs) > 0 {
		for _, family := range []string{"-4", "-6"} {
			b, e := r.Run(cmd("ip", family, "-j", "rule", "show"))
			if e != nil {
				return ErrSetup
			}
			var rules []struct {
				Priority int `json:"priority"`
			}
			if json.Unmarshal(b, &rules) != nil {
				return ErrSetup
			}
			for _, rule := range rules {
				if rule.Priority >= 10000 && rule.Priority <= 10010 {
					return errors.New("reserved MorphNet policy priorities 10000–10010 are occupied")
				}
			}
			b, e = r.Run(cmd("ip", family, "-j", "route", "show", "table", "51889"))
			if e == nil && strings.TrimSpace(string(b)) != "[]" {
				return errors.New("reserved MorphNet routing table 51889 is occupied")
			}
		}
	}
	return nil
}

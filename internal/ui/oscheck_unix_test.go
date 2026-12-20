//go:build !windows

package ui

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient/sshtest"
)

// fakeSystem makes the server's uname answer like a system of vendor. A
// mark wins over the os-release file of the machine the test runs on.
func fakeSystem(t *testing.T, dir, vendor string) {
	t.Helper()
	script := "#!/bin/sh\necho Linux\necho '@mark " + vendor + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "uname"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// open connects to srv and lays the session out, which starts its shell.
// The login is stored unless s.noStore is set.
func (s *testScreen) open(t *testing.T, srv *sshtest.Server) *terminalView {
	t.Helper()
	n := len(s.a.sessions)
	s.a.connect(connectReq{host: "127.0.0.1", port: srv.Port, user: sshtest.User,
		cred: credentials{password: "secret"}, store: !s.noStore})
	s.until(t, "connect", func() bool {
		if s.a.overlay != nil {
			s.a.overlay.answer(true)
			s.a.overlay = nil
		}
		return !s.a.connecting
	})
	if len(s.a.sessions) != n+1 {
		t.Fatalf("no session: %q", s.a.toast.msg)
	}
	return s.a.sessions[n]
}

// until draws frames and runs posted work until done.
func (s *testScreen) until(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: timeout", what)
		}
		s.a.drain()
		if s.a.current() != nil {
			s.frame()
		}
	}
}

func (s *testScreen) storedOS(t *testing.T) []string {
	t.Helper()
	_, cfg, err := config.Open(s.a.store.Path, "password")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range cfg.Connections {
		out = append(out, c.OS)
	}
	return out
}

func TestOSFoundOnEveryConnect(t *testing.T) {
	bin := t.TempDir()
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", LocalShell: true,
		Env: []string{"PATH=" + bin + ":" + os.Getenv("PATH")}})
	s := newTestScreen(t)

	fakeSystem(t, bin, "debian")
	tv := s.open(t, srv)
	if tv.os != "" {
		t.Errorf("vendor %q before the first check", tv.os)
	}
	s.until(t, "first check", func() bool { return tv.os == "debian" })
	if got := s.storedOS(t); len(got) != 1 || got[0] != "debian" {
		t.Fatalf("stored %q", got)
	}
	s.a.closeSession(tv)
	s.frame()
	if c := s.a.cfg.Connections; len(c) != 1 || c[0].OS != "debian" {
		t.Fatalf("connections: %+v", c)
	}

	// The server was installed anew: the old icon shows until the check.
	fakeSystem(t, bin, "suse")
	tv = s.open(t, srv)
	if tv.os != "debian" {
		t.Errorf("tab starts with %q", tv.os)
	}
	s.until(t, "second check", func() bool { return tv.os == "suse" })
	if got := s.storedOS(t); len(got) != 1 || got[0] != "suse" {
		t.Fatalf("stored %q", got)
	}
	s.a.closeSession(tv)

	// Not stored, but the tab still gets its icon.
	s.a.cfg.Connections = nil
	s.noStore = true
	tv = s.open(t, srv)
	s.until(t, "check without storing", func() bool { return tv.os == "suse" })
	if len(s.a.cfg.Connections) != 0 {
		t.Errorf("connection was stored: %+v", s.a.cfg.Connections)
	}
	s.a.closeSession(tv)
}

// A server with room for the shell only must not lose it to the check.
func TestOSCheckLeavesShellAlone(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", MaxSessions: 1, NoPublicKey: true})
	s := newTestScreen(t, config.Connection{Host: "127.0.0.1", Port: srv.Port, User: sshtest.User, OS: "arch"})
	tv := s.open(t, srv)
	s.until(t, "shell", func() bool { return tv.shell != nil })
	for range 40 {
		time.Sleep(5 * time.Millisecond)
		s.a.drain()
		s.frame()
	}
	if len(s.a.sessions) != 1 || tv.os != "arch" || s.a.cfg.Connections[0].OS != "arch" {
		t.Errorf("sessions %d, tab %q, stored %q", len(s.a.sessions), tv.os, s.a.cfg.Connections[0].OS)
	}
	s.a.closeSession(tv)
}

func TestFinishOSCheck(t *testing.T) {
	c := config.Connection{Host: "h", Port: 22, User: "u", Password: "p", OS: "arch"}
	s := newTestScreen(t, c)
	tv := &terminalView{app: s.a, os: "arch", login: loginInfo{host: "h", port: 22, user: "u"}}

	s.a.finishOSCheck(tv, "", errors.New("no answer"))
	if tv.os != "arch" || s.a.cfg.Connections[0].OS != "arch" {
		t.Error("an unanswered check changed the vendor")
	}
	gen := s.a.sync.gen
	s.a.finishOSCheck(tv, "arch", nil)
	if s.a.sync.gen != gen {
		t.Error("the same vendor was saved again")
	}
	s.a.finishOSCheck(tv, "suse", nil)
	if e := s.a.cfg.Connections[0]; tv.os != "suse" || e.OS != "suse" || e.Password != "p" || s.a.sync.gen == gen {
		t.Errorf("tab %q, stored %+v", tv.os, e)
	}
	// Deleted while the check ran.
	s.a.cfg.Connections = nil
	s.a.finishOSCheck(tv, "debian", nil)
	if tv.os != "debian" || len(s.a.cfg.Connections) != 0 {
		t.Errorf("tab %q, stored %+v", tv.os, s.a.cfg.Connections)
	}
}

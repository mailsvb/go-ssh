//go:build !windows

package ui

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"gioui.org/layout"
	"golang.org/x/crypto/ssh"

	"go-ssh/internal/config"
	"go-ssh/internal/conn"
	"go-ssh/internal/sshclient/sshtest"
)

func TestShellEndLost(t *testing.T) {
	status := &ssh.ExitError{Waitmsg: ssh.Waitmsg{}}
	missing := &ssh.ExitMissingError{}
	for _, c := range []struct {
		name      string
		end       shellEnd
		typedExit bool
		lost      bool
	}{
		{"status 0", shellEnd{}, false, false},
		{"status 0, connection gone too", shellEnd{connLost: true}, false, false},
		{"other status", shellEnd{err: status}, false, false},
		{"no status, connection up", shellEnd{err: missing}, false, false},
		{"connection lost", shellEnd{err: missing, connLost: true}, false, true},
		{"hung up on exit", shellEnd{err: missing, connLost: true}, true, false},
		{"copy error, connection lost", shellEnd{err: io.ErrUnexpectedEOF, connLost: true}, false, true},
	} {
		if got := c.end.lost(c.typedExit); got != c.lost {
			t.Errorf("%s: lost = %v", c.name, got)
		}
	}
}

func TestExitTracker(t *testing.T) {
	for in, want := range map[string]bool{
		"exit\r":            true,
		"  logout \r":       true,
		"exit 3\r":          true,
		"quit\r":            true,
		"exix\x7ft\r":       true,
		"ls\x15exit\r":      true,
		"ls\x03\x04":        true,
		"\x04":              true,
		"ls\x04":            false, // lists completions
		"exit":              false,
		"exit\rls\r":        false,
		"exit\r\r":          false,
		"exits\r":           false,
		"echo exit\r":       false,
		"\x1b[Aexit\r":      false, // appended to a line from the history
		"\x1b[A\rexit\r":    true,
		"\x7f\x7fexit\r":    true,
		"exit\rreboot\r":    false,
		"sudo reboot now\r": false,
	} {
		var tr exitTracker
		now := time.Now()
		for _, b := range []byte(in) { // as typed
			tr.feed([]byte{b}, now)
		}
		if got := tr.exited(now.Add(time.Second)); got != want {
			t.Errorf("%q: %v", in, got)
		}
		if tr.exited(now.Add(typedExitFor)) {
			t.Errorf("%q still counts later", in)
		}
	}
}

func TestRetryDelay(t *testing.T) {
	last := time.Duration(0)
	for i := range 20 {
		d := retryDelay(i)
		if d < last || d > 30*time.Second {
			t.Errorf("delay %d: %v after %v", i, d, last)
		}
		last = d
	}
	if last != 30*time.Second {
		t.Errorf("last delay %v", last)
	}
}

func setDelays(t *testing.T, retry, auth time.Duration) {
	r, a := retryDelays, authRetryDelay
	retryDelays, authRetryDelay = []time.Duration{retry}, auth
	t.Cleanup(func() { retryDelays, authRetryDelay = r, a })
}

func (tv *terminalView) testType(s string) {
	tv.typeBytes(layout.Context{Now: time.Now()}, []byte(s))
}

func (tv *terminalView) text() string {
	var b strings.Builder
	tv.term.WriteText(&b)
	return b.String()
}

// openShell connects to srv and waits for the shell.
func (s *testScreen) openShell(t *testing.T, srv *sshtest.Server) *terminalView {
	t.Helper()
	tv := s.open(t, srv)
	s.until(t, "shell", func() bool { return tv.shell != nil && strings.Contains(tv.text(), "welcome") })
	return tv
}

func TestExitClosesTab(t *testing.T) {
	setDelays(t, time.Hour, time.Hour)
	for _, cmd := range []string{"exit\r", "vanish\r", "quit\r"} {
		srv := sshtest.New(t, "secret")
		s := newTestScreen(t)
		tv := s.openShell(t, srv)
		tv.testType(cmd)
		s.until(t, cmd, func() bool { return len(s.a.sessions) == 0 })
		if tv.ctx.Err() == nil {
			t.Errorf("%q: session goes on", cmd)
		}
	}
}

func TestReconnect(t *testing.T) {
	setDelays(t, 20*time.Millisecond, time.Hour)
	for name, cut := range map[string]func(*sshtest.Server, *terminalView){
		"connection lost": func(srv *sshtest.Server, _ *terminalView) { srv.DropAll() },
		"shell killed":    func(_ *sshtest.Server, tv *terminalView) { tv.testType("killed") },
	} {
		for _, hidden := range []bool{false, true} {
			srv := sshtest.New(t, "secret")
			s := newTestScreen(t)
			tv := s.openShell(t, srv)
			tv.testType("before")
			s.until(t, "echo", func() bool { return strings.Contains(tv.text(), "before") })
			old, oldID := tv.cn, s.a.conns.List()[0].ID
			if hidden {
				s.a.activate(-1)
			}
			cut(srv, tv)
			s.until(t, name, func() bool { return tv.cn != old && tv.link.state == linkUp && tv.shell != nil })
			if len(s.a.sessions) != 1 || s.a.sessions[0] != tv {
				t.Fatalf("%s: tabs %v", name, s.a.sessions)
			}
			tv.testType("after")
			s.until(t, "echo after", func() bool { return strings.Contains(tv.text(), "after") })
			txt, at := tv.text(), 0
			for _, want := range []string{"before", "Connection lost", "Reconnected", "welcome", "after"} {
				i := strings.Index(txt[at:], want)
				if i < 0 {
					t.Fatalf("%s: %q missing in %q", name, want, txt)
				}
				at += i
			}
			s.until(t, "registry", func() bool { return len(s.a.conns.List()) == 1 })
			if s.a.conns.List()[0].ID == oldID {
				t.Errorf("%s: the new connection has the old ID", name)
			}
			// The user can still end it.
			tv.testType("exit\r")
			s.until(t, "exit", func() bool { return len(s.a.sessions) == 0 })
		}
	}
}

func (s *testScreen) lose(t *testing.T, srv *sshtest.Server, tv *terminalView) {
	t.Helper()
	srv.DropAll()
	s.until(t, "loss", func() bool { return tv.link.state != linkUp })
}

func TestEnterReconnectsAndInputIsDropped(t *testing.T) {
	setDelays(t, time.Hour, time.Hour)
	srv := sshtest.New(t, "secret")
	s := newTestScreen(t)
	tv := s.openShell(t, srv)
	s.lose(t, srv, tv)
	tv.testType("rm -rf important")
	if tv.link.state != linkWaiting {
		t.Fatalf("state %v", tv.link.state)
	}
	tv.testType("\r")
	s.until(t, "reconnect", func() bool { return tv.link.state == linkUp })
	tv.testType("marker")
	s.until(t, "echo", func() bool { return strings.Contains(tv.text(), "marker") })
	if strings.Contains(tv.text(), "important") {
		t.Errorf("old input reached the new shell: %q", tv.text())
	}
}

func TestCloseWhileReconnecting(t *testing.T) {
	setDelays(t, 20*time.Millisecond, time.Hour)
	for _, dialing := range []bool{false, true} {
		srv := sshtest.New(t, "secret")
		s := newTestScreen(t)
		tv := s.openShell(t, srv)
		s.lose(t, srv, tv)
		if dialing {
			tv.retryNow()
		}
		s.a.closeSession(tv)
		time.Sleep(300 * time.Millisecond) // an attempt would be through
		s.a.drain()
		time.Sleep(100 * time.Millisecond)
		if len(s.a.sessions) != 0 || srv.Open() != 0 || len(s.a.conns.List()) != 0 {
			t.Errorf("dialing %v: %d tabs, %d connections, %d listed", dialing, len(s.a.sessions), srv.Open(), len(s.a.conns.List()))
		}
	}
}

func TestRefusedLoginStops(t *testing.T) {
	setDelays(t, time.Millisecond, time.Millisecond)
	srv := sshtest.New(t, "secret")
	s := newTestScreen(t)
	tv := s.openShell(t, srv)
	srv.SetPassword("changed")
	before := srv.Logins()
	s.lose(t, srv, tv)
	s.until(t, "stop", func() bool { return tv.link.state == linkStopped })
	if n := srv.Logins() - before; n != maxAuthRefused {
		t.Errorf("%d logins tried", n)
	}
	if !strings.Contains(tv.link.reason, "uthentication failed") {
		t.Errorf("reason %q", tv.link.reason)
	}
	s.frame()
	srv.SetPassword("secret")
	tv.retryNow()
	s.until(t, "reconnect", func() bool { return tv.link.state == linkUp })
}

func TestChangedHostKeyStops(t *testing.T) {
	setDelays(t, time.Millisecond, time.Millisecond)
	srv := sshtest.New(t, "secret")
	other := sshtest.New(t, "secret")
	s := newTestScreen(t)
	tv := s.openShell(t, srv)
	good := tv.login.hostKey
	bad := config.HostKey{Type: good.Type, Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(other.Signer.PublicKey())))}
	s.a.cfg.Connections[0].HostKey = &bad
	before := srv.Logins()
	s.lose(t, srv, tv)
	s.until(t, "stop", func() bool { return tv.link.state == linkStopped })
	if srv.Logins() != before || s.a.overlay != nil || !strings.Contains(tv.link.reason, "host key") {
		t.Errorf("logins %d, overlay %v, reason %q", srv.Logins()-before, s.a.overlay, tv.link.reason)
	}
	// Accepted in another tab.
	s.a.cfg.Connections[0].HostKey = &good
	tv.retryNow()
	s.until(t, "reconnect", func() bool { return tv.link.state == linkUp })
}

func TestEditorSurvivesReconnect(t *testing.T) {
	setDelays(t, time.Hour, time.Hour)
	srv := sshtest.NewWith(t, sshtest.Options{Password: "secret", SFTP: true})
	s := newTestScreen(t)
	tv := s.openShell(t, srv)
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	tv.openEditor(file)
	fe := tv.editor
	s.until(t, "load", func() bool { return fe.state == edReady })
	fe.editor.SetText("new text")
	fe.setText("new text")

	s.lose(t, srv, tv)
	fe.save(false)
	s.until(t, "failed save", func() bool { return !fe.saving })
	if !fe.statusErr || !fe.modified() {
		t.Fatalf("status %q, modified %v", fe.status, fe.modified())
	}
	tv.retryNow()
	s.until(t, "reconnect", func() bool { return tv.link.state == linkUp })
	if tv.editor != fe || fe.txt != "new text" {
		t.Fatal("the editor lost its text")
	}
	fe.save(false)
	s.until(t, "save", func() bool { return !fe.saving })
	if data, _ := os.ReadFile(file); string(data) != "new text" || fe.statusErr {
		t.Errorf("file %q, status %q", data, fe.status)
	}
}

func TestPanelAndTransfersAfterLoss(t *testing.T) {
	setDelays(t, time.Hour, time.Hour)
	srv := sshtest.New(t, "secret")
	s := newTestScreen(t)
	tv := s.openShell(t, srv)
	p := tv.files
	p.open, p.frac = true, 0.3
	ended := make(chan error, 1)
	p.xfers.busy = true // keeps the job queued
	p.xfers.download("/x", filepath.Join(t.TempDir(), "x"), false, func(err error) { ended <- err })
	s.lose(t, srv, tv)
	if err := <-ended; err == nil {
		t.Error("the queued job ended without an error")
	}
	tv.retryNow()
	s.until(t, "reconnect", func() bool { return tv.link.state == linkUp })
	n := tv.files
	if n == p || !n.open || n.frac != 0.3 || n.cn != tv.cn || n.ctx.Err() != nil {
		t.Errorf("panel not renewed: %+v", n)
	}
	if len(n.xfers.jobs) != 1 || n.xfers.jobs[0].state != xferFailed || n.xfers.jobs[0].err != xferLost {
		t.Errorf("jobs %+v", n.xfers.jobs)
	}
}

func TestLostReason(t *testing.T) {
	for want, e := range map[string]shellEnd{
		"The server closed the connection.": {connErr: io.EOF},
		"The server stopped answering.":     {connErr: conn.ErrTimeout},
		"Connection refused.": {connErr: &net.OpError{Op: "dial", Net: "tcp",
			Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}},
		"Disconnect.": {connErr: errors.New("ssh: disconnect")},
	} {
		if got := e.reason(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

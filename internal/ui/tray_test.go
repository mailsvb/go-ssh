package ui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/native"
	"go-ssh/internal/sshclient/sshtest"
)

// settle waits for the running connection attempt, trusting the host key.
func (s *testScreen) settle(t *testing.T) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); s.a.connecting; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("connect did not finish")
		}
		s.a.drain()
		if s.a.overlay != nil {
			s.a.overlay.answer(true)
			s.a.overlay = nil
		}
	}
}

func TestTrayConnect(t *testing.T) {
	srv := sshtest.New(t, "secret")
	web := config.Connection{Alias: "web", Host: "127.0.0.1", Port: srv.Port, User: sshtest.User, Password: "secret"}
	s := newTestScreen(t, config.Connection{Host: "other", Port: 22, User: "bob"}, web)
	a := s.a
	t.Cleanup(func() {
		for _, tv := range a.sessions {
			tv.close()
		}
	})

	// Each pick opens another tab, also from an open session.
	for n := 1; n <= 2; n++ {
		a.trayConnect(web.Label())
		if !a.connecting {
			t.Fatalf("pick %d does not connect: %q", n, a.toast.msg)
		}
		s.settle(t)
		if len(a.sessions) != n || a.active != n-1 {
			t.Fatalf("pick %d: %d tabs, tab %d shown, %q", n, len(a.sessions), a.active, a.toast.msg)
		}
	}
	if len(a.cfg.Connections) != 2 || a.cfg.Connections[1].Alias != "web" {
		t.Errorf("stored connections changed: %+v", a.cfg.Connections)
	}

	// Without a stored password the filled form asks for it.
	a.trayConnect("bob@other:22")
	if a.connecting || a.current() != nil || a.form.host.Text() != "other" || a.form.user.Text() != "bob" {
		t.Errorf("no password stored: connecting %v, host %q", a.connecting, a.form.host.Text())
	}

	// A connection deleted while the menu was open.
	a.trayConnect("gone@nowhere:22")
	if a.connecting || !strings.Contains(a.toast.msg, "gone@nowhere:22") {
		t.Errorf("unknown connection: connecting %v, %q", a.connecting, a.toast.msg)
	}
}

func TestTrayConnectWhileBusyOrLocked(t *testing.T) {
	c := config.Connection{Host: "other", Port: 22, User: "bob", Password: "x"}
	s := newTestScreen(t, c)
	a := s.a

	a.connecting = true
	a.form.host.SetText("first")
	a.trayConnect(c.Label())
	if a.form.host.Text() != "first" || a.toast.msg == "" {
		t.Errorf("busy: form %q, toast %q", a.form.host.Text(), a.toast.msg)
	}
	a.connecting = false
	a.clearError()

	a.store = nil
	a.trayConnect(c.Label())
	if a.connecting || a.form.host.Text() != "first" || a.toast.msg != "" {
		t.Errorf("locked: connecting %v, form %q, toast %q", a.connecting, a.form.host.Text(), a.toast.msg)
	}
}

func TestTrayConnections(t *testing.T) {
	s := newTestScreen(t,
		config.Connection{Alias: "web", Host: "a", Port: 22, User: "root"},
		config.Connection{Host: "b", Port: 2222, User: "bob"})
	want := []native.TrayConnection{{ID: "root@a:22", Name: "web"}, {ID: "bob@b:2222", Name: "bob@b:2222"}}
	if got := s.a.trayConnections(); !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

// While the window is hidden its title is only noted: setting it would show
// the window on Windows.
func TestTitleWhileHidden(t *testing.T) {
	s := newTestScreen(t)
	a := s.a
	a.hidden = true
	a.activate(-1)
	if a.title != AppName || !a.hidden {
		t.Errorf("title %q, hidden %v", a.title, a.hidden)
	}
	a.shown()
	if a.hidden {
		t.Error("still hidden")
	}
}

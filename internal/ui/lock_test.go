package ui

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gioui.org/app"

	"go-ssh/internal/config"
	"go-ssh/internal/configsync"
)

// waitLock runs the posted work until the password card is no longer busy.
func waitLock(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		a.drain()
		if !a.lock.busy {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("lock work did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func lockApp(dir string, st config.FileState) *App {
	return &App{w: new(app.Window), th: newTheme(), form: newConnectForm(), cfg: &config.Config{},
		active: -1, loc: config.Location{Dir: dir, State: st}}
}

func TestLockMigrateThenUnlock(t *testing.T) {
	dir := t.TempDir()
	loc := config.Location{Dir: dir}
	os.WriteFile(loc.LegacyPath(), []byte("connections:\n  - host: h\n    user: u\n    password: secret\n"+
		"sync:\n  url: http://127.0.0.1:1/a\n  passphrase: oldsync\n"), 0o600)
	os.WriteFile(filepath.Join(dir, configsync.LegacyStateFile), []byte("url: http://127.0.0.1:1/a\nbase: []\n"), 0o600)

	a := lockApp(dir, config.Plain)
	a.openLock(lockMigrate)
	a.lock.pw.SetText("short")
	a.lock.confirm.SetText("short")
	a.submitLock()
	if a.lock.err == "" || a.lock.busy {
		t.Fatal("short password accepted")
	}
	a.lock.pw.SetText("new password")
	a.lock.confirm.SetText("new password!")
	a.submitLock()
	if a.lock.err == "" {
		t.Fatal("mismatch accepted")
	}
	a.lock.confirm.SetText("new password")
	a.submitLock()
	waitLock(t, a)
	if a.lock.mode != lockNone || a.store == nil {
		t.Fatalf("still locked: %q", a.lock.err)
	}
	for _, name := range []string{config.LegacyFileName, configsync.LegacyStateFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s kept", name)
		}
	}
	if _, err := os.Stat(configsync.StatePath(loc.Path())); err != nil {
		t.Fatalf("state not migrated: %v", err)
	}
	if got := a.cfg.Sync.LegacyPassphrases; len(got) != 1 || got[0] != "oldsync" {
		t.Fatalf("legacy passphrases %v", got)
	}

	// next start
	b := lockApp(dir, config.Encrypted)
	b.openLock(lockUnlock)
	b.lock.current.SetText("wrong password")
	b.submitLock()
	waitLock(t, b)
	if b.lock.mode != lockUnlock || b.lock.err != "Wrong password." {
		t.Fatalf("wrong password: mode %d err %q", b.lock.mode, b.lock.err)
	}
	b.lock.current.SetText("new password")
	b.submitLock()
	waitLock(t, b)
	if b.lock.mode != lockNone || len(b.cfg.Connections) != 1 || b.cfg.Connections[0].Password != "secret" {
		t.Fatalf("unlock: %q %+v", b.lock.err, b.cfg.Connections)
	}
	b.cfg.Sync = nil // keep the test off the network

	// change the password
	b.openLock(lockChange)
	b.lock.current.SetText("new password")
	b.lock.pw.SetText("newer password")
	b.lock.confirm.SetText("newer password")
	b.submitLock()
	waitLock(t, b)
	if b.lock.mode != lockNone {
		t.Fatalf("change: %q", b.lock.err)
	}
	if _, _, err := config.Open(loc.Path(), "newer password"); err != nil {
		t.Fatalf("new password does not open: %v", err)
	}
	if _, err := configsync.LoadState(configsync.StatePath(loc.Path()), b.store); err != nil {
		t.Fatalf("state not rekeyed: %v", err)
	}
}

func TestLockCreateAndStartOver(t *testing.T) {
	dir := t.TempDir()
	a := lockApp(dir, config.Missing)
	a.openLock(lockCreate)
	a.lock.pw.SetText("first password")
	a.lock.confirm.SetText("first password")
	a.submitLock()
	waitLock(t, a)
	if a.lock.mode != lockNone {
		t.Fatalf("create: %q", a.lock.err)
	}
	loc := config.Location{Dir: dir}
	if _, _, err := config.Open(loc.Path(), "first password"); err != nil {
		t.Fatal(err)
	}

	b := lockApp(dir, config.Encrypted)
	b.openLock(lockUnlock)
	b.startOver()
	if b.lock.mode != lockCreate {
		t.Fatalf("start over: %q", b.lock.err)
	}
	if _, err := os.Stat(loc.Path() + ".old"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(loc.Path()); !os.IsNotExist(err) {
		t.Fatal("config still there")
	}
}

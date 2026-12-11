package ui

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go-ssh/internal/config"
	"go-ssh/internal/configsync"
)

// goFS is a minimal go-fs: one file, an ETag per version, If-Match.
type goFS struct {
	mu      sync.Mutex
	data    []byte
	version int
}

func (f *goFS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	etag := fmt.Sprintf(`"v%d"`, f.version)
	switch r.Method {
	case http.MethodGet:
		if f.data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", etag)
		w.Write(f.data)
	case http.MethodPut:
		match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
		if (none == "*" && f.data != nil) || (match != "" && (f.data == nil || match != etag)) {
			http.Error(w, "Precondition Failed", http.StatusPreconditionFailed)
			return
		}
		f.data, _ = io.ReadAll(r.Body)
		f.version++
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, f.version))
	}
}

func (f *goFS) opens(password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, _, err := configsync.Open(f.data, password)
	return err == nil
}

// idle runs posted work until a has nothing running in the background.
func idle(t *testing.T, a *App) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		time.Sleep(10 * time.Millisecond)
		a.drain()
		a.mu.Lock()
		queued := len(a.queue)
		a.mu.Unlock()
		if !a.lock.busy && !a.sync.running && queued == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("background work did not finish")
		}
	}
}

func hosts(a *App) string {
	var s []string
	for _, c := range a.cfg.Connections {
		s = append(s, c.Host)
	}
	slices.Sort(s)
	return strings.Join(s, " ")
}

// legacyDevice writes a config.yaml of an older version with sync set up.
func legacyDevice(t *testing.T, url, host string) string {
	dir := t.TempDir()
	yaml := "connections:\n  - host: " + host + "\n    user: root\n    password: pw-" + host + "\n" +
		"sync:\n  url: " + url + "\n  token: tok\n  passphrase: oldsync\n"
	if err := os.WriteFile((config.Location{Dir: dir}).LegacyPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func submit(t *testing.T, a *App, mode lockMode, current, pw string) {
	t.Helper()
	a.openLock(mode)
	a.lock.current.SetText(current)
	a.lock.pw.SetText(pw)
	a.lock.confirm.SetText(pw)
	a.submitLock()
	idle(t, a)
}

// TestTwoDevicesMigrateChangeAndFollow walks two devices of an older
// version through the migration, a deletion and a password change.
func TestTwoDevicesMigrateChangeAndFollow(t *testing.T) {
	fs := &goFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	url := srv.URL + "/go-ssh/config.sync"

	// The server holds the file of the old version: both connections,
	// encrypted with the old sync passphrase.
	plain, _ := config.Marshal(map[string]any{"version": 1, "connections": []config.Connection{
		{Host: "a", Port: 22, User: "root", Password: "pw-a"},
		{Host: "b", Port: 22, User: "root", Password: "pw-b"},
	}})
	fs.data, _ = configsync.Seal(plain, "oldsync", nil)
	fs.version = 1

	// Device A migrates with a new password: the synced file follows.
	dirA := legacyDevice(t, url, "a")
	a := lockApp(dirA, config.Plain)
	submit(t, a, lockMigrate, "", "shared one")
	if a.lock.mode != lockNone {
		t.Fatalf("A migrate: %q", a.lock.err)
	}
	if a.sync.statusErr || !strings.Contains(a.sync.status, "now encrypted with the app password") {
		t.Fatalf("A sync: %q", a.sync.status)
	}
	if !fs.opens("shared one") || fs.opens("oldsync") {
		t.Fatal("synced file not re-encrypted")
	}
	if hosts(a) != "a b" || len(a.cfg.Sync.LegacyPassphrases) != 0 {
		t.Fatalf("A: %q legacy %v", hosts(a), a.cfg.Sync.LegacyPassphrases)
	}
	if _, c, err := config.Open(a.store.Path, "shared one"); err != nil || len(c.Sync.LegacyPassphrases) != 0 {
		t.Fatalf("A on disk: %v %+v", err, c)
	}

	// Device B migrates with the same password: it opens the file as is.
	dirB := legacyDevice(t, url, "b")
	b := lockApp(dirB, config.Plain)
	version := fs.version
	submit(t, b, lockMigrate, "", "shared one")
	if b.sync.statusErr || hosts(b) != "a b" || len(b.cfg.Sync.LegacyPassphrases) != 0 {
		t.Fatalf("B: %q %q legacy %v", b.sync.status, hosts(b), b.cfg.Sync.LegacyPassphrases)
	}
	if fs.version != version {
		t.Fatal("B uploaded although nothing changed")
	}

	// A deletes b; B picks the deletion up.
	a.cfg.Delete("root", "b", 22)
	if err := a.saveConfig(); err != nil {
		t.Fatal(err)
	}
	idle(t, a)
	b.startSync()
	idle(t, b)
	if hosts(a) != "a" || hosts(b) != "a" {
		t.Fatalf("after delete: A %q, B %q", hosts(a), hosts(b))
	}

	// A changes the password; B can no longer open the file.
	submit(t, a, lockChange, "shared one", "shared two")
	if a.lock.mode != lockNone || a.sync.statusErr || !fs.opens("shared two") || fs.opens("shared one") {
		t.Fatalf("A change: %q / %q", a.lock.err, a.sync.status)
	}
	b.startSync()
	idle(t, b)
	if !b.sync.wrongPassword || !b.sync.statusErr {
		t.Fatalf("B should fail: %q", b.sync.status)
	}

	// B takes the new password; a wrong one is refused first.
	submit(t, b, lockRemote, "not it", "")
	if b.lock.mode != lockRemote || !strings.Contains(b.lock.err, "does not open") {
		t.Fatalf("B wrong remote password: mode %d %q", b.lock.mode, b.lock.err)
	}
	b.lock.current.SetText("shared two")
	b.submitLock()
	idle(t, b)
	if b.lock.mode != lockNone || b.sync.statusErr || b.sync.wrongPassword {
		t.Fatalf("B remote: %q / %q", b.lock.err, b.sync.status)
	}

	// B restarts with the new password.
	b2 := lockApp(dirB, config.Encrypted)
	submit(t, b2, lockUnlock, "shared two", "")
	if b2.lock.mode != lockNone || hosts(b2) != "a" || b2.sync.statusErr {
		t.Fatalf("B restart: %q %q %q", b2.lock.err, hosts(b2), b2.sync.status)
	}
	for _, d := range []string{dirA, dirB} {
		for _, name := range []string{config.LegacyFileName, configsync.LegacyStateFile} {
			if _, err := os.Stat(d + "/" + name); !os.IsNotExist(err) {
				t.Fatalf("%s left in %s", name, d)
			}
		}
	}
}

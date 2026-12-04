package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRoundTripAndUpsert(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), "sub", FileName)}
	c, err := s.Load()
	if err != nil || len(c.Connections) != 0 {
		t.Fatalf("load missing: %v %v", c, err)
	}
	c.Upsert(Connection{Host: "h", Port: 22, User: "u", Password: "p1"})
	c.Upsert(Connection{Host: "h", Port: 2222, User: "u", Password: "p2"})
	c.Upsert(Connection{Host: "H", Port: 22, User: "u", Password: "p3",
		HostKey: &HostKey{Type: "ssh-ed25519", Fingerprint: "SHA256:x", Key: "ssh-ed25519 AAAA"}})
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(s.Path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("perm = %v", st.Mode().Perm())
	}
	c2, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c2.Connections) != 2 {
		t.Fatalf("want 2 entries, got %d", len(c2.Connections))
	}
	got, ok := c2.Find("u", "h", 22)
	if !ok || got.Password != "p3" || got.HostKey == nil || got.HostKey.Fingerprint != "SHA256:x" {
		t.Fatalf("find: %+v %v", got, ok)
	}
	if got.Label() != "u@H:22" {
		t.Errorf("label = %q", got.Label())
	}
}

func TestPrivateKeyRoundTrip(t *testing.T) {
	s := Store{Path: filepath.Join(t.TempDir(), FileName)}
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\nBG5vbmUAAAAEbm9uZQ==\n-----END OPENSSH PRIVATE KEY-----\n"
	c := &Config{}
	c.Upsert(Connection{Host: "h", Port: 22, User: "u", PrivateKey: key, KeyPassphrase: "pp"})
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(s.Path)
	if !strings.Contains(string(data), "private_key: |") {
		t.Errorf("key not written as a block:\n%s", data)
	}
	c2, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	got, _ := c2.Find("u", "h", 22)
	if got.PrivateKey != key || got.KeyPassphrase != "pp" || got.Password != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestLoadDefaultsPort(t *testing.T) {
	p := filepath.Join(t.TempDir(), FileName)
	os.WriteFile(p, []byte("connections:\n  - host: a\n    user: b\n"), 0o600)
	c, err := Store{Path: p}.Load()
	if err != nil || c.Connections[0].Port != 22 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestResolvePrefersExeDir(t *testing.T) {
	exeDir := t.TempDir()
	userDir := t.TempDir()
	exe := filepath.Join(exeDir, "go-ssh")

	p, err := resolve(exe, userDir, nil, nil)
	if err != nil || p != filepath.Join(userDir, AppDir, FileName) {
		t.Fatalf("no exe-dir file: %q %v", p, err)
	}
	os.WriteFile(filepath.Join(exeDir, FileName), []byte("connections: []\n"), 0o600)
	p, err = resolve(exe, userDir, nil, nil)
	if err != nil || p != filepath.Join(exeDir, FileName) {
		t.Fatalf("exe-dir file: %q %v", p, err)
	}
}

func TestAddressIPv6(t *testing.T) {
	if a := Address("::1", 22); a != "[::1]:22" {
		t.Fatal(a)
	}
}

func TestEdit(t *testing.T) {
	c := &Config{Connections: []Connection{{Host: "Example.com", Port: 22, User: "alice", Password: "pw", PrivateKey: "KEY"}}}
	c.Edit("alice", "example.com", 22, func(e *Connection) { e.Password = "new" })
	if len(c.Connections) != 1 || c.Connections[0].Password != "new" || c.Connections[0].PrivateKey != "KEY" {
		t.Fatalf("edit existing: %+v", c.Connections)
	}
	c.Edit("bob", "example.com", 2222, func(e *Connection) { e.Password = "b" })
	if len(c.Connections) != 2 {
		t.Fatalf("append: %+v", c.Connections)
	}
	if e := c.Connections[1]; e.User != "bob" || e.Host != "example.com" || e.Port != 2222 || e.Password != "b" {
		t.Fatalf("new entry: %+v", e)
	}
}

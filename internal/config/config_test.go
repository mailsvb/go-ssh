package config

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := NewStore(filepath.Join(dir, FileName), "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRoundTripAndUpsert(t *testing.T) {
	s := newStore(t, filepath.Join(t.TempDir(), "sub"))
	c := &Config{}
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
	data, _ := os.ReadFile(s.Path)
	if strings.Contains(string(data), "p3") || strings.Contains(string(data), "connections") {
		t.Fatalf("plaintext on disk:\n%s", data)
	}
	_, c2, err := Open(s.Path, "correct horse")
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
	if _, _, err := Open(s.Path, "wrong"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
}

func TestSaveKeepsSalt(t *testing.T) {
	s := newStore(t, t.TempDir())
	if err := s.Save(&Config{}); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(s.Path)
	s2, _, err := Open(s.Path, "correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Save(&Config{}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(s.Path)
	n := len(fileMagic) + 3 + 16
	if !bytes.Equal(a[:n], b[:n]) {
		t.Fatal("the salt changed on save")
	}
}

func TestPrivateKeyRoundTrip(t *testing.T) {
	s := newStore(t, t.TempDir())
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAA\nBG5vbmUAAAAEbm9uZQ==\n-----END OPENSSH PRIVATE KEY-----\n"
	c := &Config{}
	c.Upsert(Connection{Host: "h", Port: 22, User: "u", PrivateKey: key, KeyPassphrase: "pp"})
	if err := s.SaveVerified(c); err != nil {
		t.Fatal(err)
	}
	data, _ := Marshal(c)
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

func TestLoadPlainDefaultsPort(t *testing.T) {
	p := filepath.Join(t.TempDir(), LegacyFileName)
	os.WriteFile(p, []byte("connections:\n  - host: a\n    user: b\n"), 0o600)
	c, err := LoadPlain(p)
	if err != nil || c.Connections[0].Port != 22 {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestLocate(t *testing.T) {
	exeDir := t.TempDir()
	userDir := t.TempDir()
	exe := filepath.Join(exeDir, "go-ssh")
	appDir := filepath.Join(userDir, AppDir)

	check := func(name, dir string, st FileState) {
		t.Helper()
		l, err := locate(exe, userDir, nil, nil)
		if err != nil || l.Dir != dir || l.State != st {
			t.Fatalf("%s: %+v %v", name, l, err)
		}
	}
	check("nothing", appDir, Missing)
	os.MkdirAll(appDir, 0o700)
	os.WriteFile(filepath.Join(appDir, LegacyFileName), []byte("connections: []\n"), 0o600)
	check("legacy in user dir", appDir, Plain)
	os.WriteFile(filepath.Join(appDir, FileName), []byte("x"), 0o600)
	check("both in user dir", appDir, Encrypted)

	os.WriteFile(filepath.Join(exeDir, LegacyFileName), []byte("connections: []\n"), 0o600)
	check("legacy next to exe", exeDir, Plain)
	os.WriteFile(filepath.Join(exeDir, FileName), []byte("x"), 0o600)
	check("encrypted next to exe", exeDir, Encrypted)
	os.Remove(filepath.Join(exeDir, LegacyFileName))
	check("only encrypted next to exe", exeDir, Encrypted)
}

func TestAdoptPassword(t *testing.T) {
	c := &Config{Sync: &SyncSettings{URL: "u", Passphrase: "old"}}
	c.AdoptPassword("new password")
	if c.Sync.Passphrase != "" || len(c.Sync.LegacyPassphrases) != 1 || c.Sync.LegacyPassphrases[0] != "old" {
		t.Fatalf("different: %+v", c.Sync)
	}
	c.Sync.AddLegacy("old")
	c.Sync.AddLegacy("older")
	if len(c.Sync.LegacyPassphrases) != 2 {
		t.Fatalf("add: %+v", c.Sync)
	}
	c.Sync.DropLegacy([]string{"old", "older"})
	if c.Sync.LegacyPassphrases != nil {
		t.Fatalf("drop: %+v", c.Sync)
	}
	c = &Config{Sync: &SyncSettings{URL: "u", Passphrase: "same"}}
	c.AdoptPassword("same")
	if c.Sync.Passphrase != "" || len(c.Sync.LegacyPassphrases) != 0 {
		t.Fatalf("same: %+v", c.Sync)
	}
	c = &Config{}
	c.AdoptPassword("x") // no sync: nothing to do
}

func TestMigrateFromPlain(t *testing.T) {
	dir := t.TempDir()
	l := Location{Dir: dir}
	os.WriteFile(l.LegacyPath(), []byte("connections:\n  - host: a\n    user: b\n    password: secret\n"+
		"sync:\n  url: https://x/a\n  passphrase: old\n"), 0o600)
	c, err := LoadPlain(l.LegacyPath())
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewStore(l.Path(), "new password")
	if err != nil {
		t.Fatal(err)
	}
	c.AdoptPassword(s.Password())
	if err := s.SaveVerified(c); err != nil {
		t.Fatal(err)
	}
	if err := RemoveIfExists(l.LegacyPath()); err != nil {
		t.Fatal(err)
	}
	if stateOf(dir) != Encrypted {
		t.Fatal("not encrypted after migration")
	}
	_, got, err := Open(l.Path(), "new password")
	if err != nil {
		t.Fatal(err)
	}
	if got.Connections[0].Password != "secret" || len(got.Sync.LegacyPassphrases) != 1 || got.Sync.Passphrase != "" {
		t.Fatalf("got %+v %+v", got.Connections, got.Sync)
	}
}

func TestRekey(t *testing.T) {
	dir := t.TempDir()
	s := newStore(t, dir)
	c := &Config{Connections: []Connection{{Host: "a", Port: 22, User: "b"}}}
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	s2, err := NewStore(s.Path, "another one")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.SaveVerified(c); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Open(s.Path, "correct horse"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("old password still opens: %v", err)
	}
	if _, _, err := Open(s.Path, "another one"); err != nil {
		t.Fatal(err)
	}
}

func TestSetAside(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, FileName)
	os.WriteFile(p, []byte("x"), 0o600)
	if err := SetAside(p); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p + ".old"); err != nil || stateOf(dir) != Missing {
		t.Fatalf("set aside: %v", err)
	}
	if err := SetAside(p); err != nil {
		t.Fatalf("missing file: %v", err)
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

func TestDelete(t *testing.T) {
	c := &Config{Connections: []Connection{{Host: "a", Port: 22, User: "u"}, {Host: "b", Port: 22, User: "u"}}}
	keep := c.Connections
	if !c.Delete("u", "A", 22) || len(c.Connections) != 1 || c.Connections[0].Host != "b" {
		t.Fatalf("delete: %+v", c.Connections)
	}
	if keep[0].Host != "a" {
		t.Fatal("delete changed the old slice")
	}
	if c.Delete("u", "a", 22) {
		t.Fatal("deleted twice")
	}
}

func TestCryptoRoundTripAndClone(t *testing.T) {
	s := newStore(t, t.TempDir())
	c := &Config{Crypto: &CryptoSettings{
		KeyExchanges: []string{"mlkem768x25519-sha256"},
		Ciphers:      []string{"chacha20-poly1305@openssh.com"},
		MACs:         []string{"hmac-sha2-256-etm@openssh.com"},
		HostKeys:     []string{"ssh-ed25519"},
	}}
	if err := s.Save(c); err != nil {
		t.Fatal(err)
	}
	back, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if back.Crypto == nil || back.Crypto.Ciphers[0] != "chacha20-poly1305@openssh.com" || back.Crypto.HostKeys[0] != "ssh-ed25519" {
		t.Fatalf("crypto = %+v", back.Crypto)
	}
	cl := c.Clone()
	cl.Crypto.Ciphers[0] = "changed"
	if c.Crypto.Ciphers[0] != "chacha20-poly1305@openssh.com" {
		t.Error("Clone shares the crypto lists")
	}
	if (&Config{}).Clone().Crypto != nil {
		t.Error("Clone of no crypto settings is not nil")
	}
}

func TestAlias(t *testing.T) {
	c := Connection{Host: "h", Port: 22, User: "u"}
	if c.Name() != "u@h:22" {
		t.Errorf("name without alias: %q", c.Name())
	}
	named := c
	named.Alias = "web"
	if named.Name() != "web" || named.Label() != "u@h:22" {
		t.Errorf("name %q, label %q", named.Name(), named.Label())
	}
	if named.Equal(c) || !named.Same(c) {
		t.Error("an alias must count as a change of the same connection")
	}

	path := filepath.Join(t.TempDir(), FileName)
	st, err := NewStore(path, "password")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(&Config{Connections: []Connection{named, {Host: "x", Port: 22, User: "u"}}}); err != nil {
		t.Fatal(err)
	}
	_, got, err := Open(path, "password")
	if err != nil {
		t.Fatal(err)
	}
	if got.Connections[0].Alias != "web" || got.Connections[1].Alias != "" {
		t.Fatalf("round trip: %+v", got.Connections)
	}
}

func TestOS(t *testing.T) {
	c := Connection{Host: "h", Port: 22, User: "u"}
	found := c
	found.OS = "debian"
	if found.Equal(c) || !found.Same(c) {
		t.Error("a found OS must count as a change of the same connection")
	}
	path := filepath.Join(t.TempDir(), FileName)
	st, err := NewStore(path, "password")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(&Config{Connections: []Connection{found}}); err != nil {
		t.Fatal(err)
	}
	_, got, err := Open(path, "password")
	if err != nil || got.Connections[0].OS != "debian" {
		t.Fatalf("round trip: %v %+v", err, got)
	}
	plain, err := Marshal(Config{Connections: []Connection{c}})
	if err != nil || strings.Contains(string(plain), "os:") {
		t.Errorf("an unknown OS is written: %v\n%s", err, plain)
	}
}

func TestMCPSettings(t *testing.T) {
	var off *MCPSettings
	if off.Clone() != nil || off.ListenPort() != DefaultMCPPort {
		t.Fatal("nil settings")
	}
	if a, b := NewMCPPath(), NewMCPPath(); a == b || len(a) != 33 || a[0] != '/' {
		t.Fatalf("paths %q, %q", a, b)
	}

	st, err := NewStore(filepath.Join(t.TempDir(), FileName), "password")
	if err != nil {
		t.Fatal(err)
	}
	c := &Config{}
	if data, _ := Marshal(c); strings.Contains(string(data), "mcp") {
		t.Errorf("default config mentions mcp: %s", data)
	}
	c.MCP = &MCPSettings{Enabled: true, AllInterfaces: true, Port: 9000, Path: NewMCPPath()}
	if err := st.SaveVerified(c); err != nil {
		t.Fatal(err)
	}
	back, err := st.Load()
	if err != nil || back.MCP == nil || *back.MCP != *c.MCP {
		t.Fatalf("read back %+v, %v", back.MCP, err)
	}
	cl := c.Clone()
	cl.MCP.Port = 1
	if c.MCP.Port != 9000 {
		t.Error("Clone shares the MCP settings")
	}
}

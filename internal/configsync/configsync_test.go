package configsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"go-ssh/internal/config"
)

func TestEnvelopeRoundTrip(t *testing.T) {
	plain := []byte("connections: []\n")
	sealed, err := Seal(plain, "secret", nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _, err := Open(sealed, "secret")
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("Open = %q, %v", got, err)
	}
	if _, _, err := Open(sealed, "wrong"); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("wrong password: %v", err)
	}
}

func conn(user, host string, f func(*config.Connection)) config.Connection {
	c := config.Connection{User: user, Host: host, Port: 22}
	if f != nil {
		f(&c)
	}
	return c
}

func pw(p string) func(*config.Connection) {
	return func(c *config.Connection) { c.Password = p }
}

func hk(fp string) func(*config.Connection) {
	return func(c *config.Connection) {
		c.HostKey = &config.HostKey{Type: "ssh-ed25519", Fingerprint: fp, Key: "k" + fp}
	}
}

func alias(name string) func(*config.Connection) {
	return func(c *config.Connection) { c.Alias = name }
}

func system(os string) func(*config.Connection) {
	return func(c *config.Connection) { c.OS = os }
}

func labels(list []config.Connection) string {
	var s []string
	for _, c := range list {
		v := c.Label() + "/" + c.Password
		if c.HostKey != nil {
			v += "/" + c.HostKey.Fingerprint
		}
		if c.Alias != "" {
			v += "/as " + c.Alias
		}
		if c.OS != "" {
			v += "/on " + c.OS
		}
		s = append(s, v)
	}
	return strings.Join(s, " ")
}

func TestMerge(t *testing.T) {
	a := conn("root", "a", pw("1"))
	b := conn("root", "b", pw("1"))
	tests := []struct {
		name                string
		base, local, remote []config.Connection
		want                string
		conflicts           int
	}{
		{"remote added", nil, []config.Connection{a}, []config.Connection{a, b},
			"root@a:22/1 root@b:22/1", 0},
		{"local added", []config.Connection{a}, []config.Connection{a, b}, []config.Connection{a},
			"root@a:22/1 root@b:22/1", 0},
		{"remote edit", []config.Connection{a}, []config.Connection{a}, []config.Connection{conn("root", "a", pw("2"))},
			"root@a:22/2", 0},
		{"local edit", []config.Connection{a}, []config.Connection{conn("root", "a", pw("2"))}, []config.Connection{a},
			"root@a:22/2", 0},
		{"both edit different fields", []config.Connection{a},
			[]config.Connection{conn("root", "a", func(c *config.Connection) { c.Password = "1"; hk("X")(c) })},
			[]config.Connection{conn("root", "a", pw("2"))},
			"root@a:22/2/X", 0},
		{"both edit same field", []config.Connection{a},
			[]config.Connection{conn("root", "a", pw("L"))}, []config.Connection{conn("root", "a", pw("R"))},
			"root@a:22/L", 1},
		{"remote deleted unchanged", []config.Connection{a, b}, []config.Connection{a, b}, []config.Connection{a},
			"root@a:22/1", 0},
		{"remote deleted but changed here", []config.Connection{a, b},
			[]config.Connection{a, conn("root", "b", pw("2"))}, []config.Connection{a},
			"root@a:22/1 root@b:22/2", 0},
		{"local deleted unchanged", []config.Connection{a, b}, []config.Connection{a}, []config.Connection{a, b},
			"root@a:22/1", 0},
		{"added on both sides", nil,
			[]config.Connection{conn("root", "A", hk("X"))}, []config.Connection{conn("root", "a", pw("2"))},
			"root@A:22/2/X", 0},
		{"host key on both sides differs", nil,
			[]config.Connection{conn("root", "a", hk("X"))}, []config.Connection{conn("root", "a", hk("Y"))},
			"root@a:22//X", 1},
		{"alias set remotely, password changed here", []config.Connection{conn("root", "a", nil)},
			[]config.Connection{conn("root", "a", pw("2"))}, []config.Connection{conn("root", "a", alias("web"))},
			"root@a:22/2/as web", 0},
		{"alias removed here", []config.Connection{conn("root", "a", alias("web"))},
			[]config.Connection{conn("root", "a", nil)}, []config.Connection{conn("root", "a", alias("web"))},
			"root@a:22/", 0},
		{"alias differs on both sides", []config.Connection{conn("root", "a", nil)},
			[]config.Connection{conn("root", "a", alias("L"))}, []config.Connection{conn("root", "a", alias("R"))},
			"root@a:22//as L", 1},
		{"system found remotely", []config.Connection{conn("root", "a", nil)},
			[]config.Connection{conn("root", "a", pw("2"))}, []config.Connection{conn("root", "a", system("arch"))},
			"root@a:22/2/on arch", 0},
		{"system found here", []config.Connection{conn("root", "a", system("arch"))},
			[]config.Connection{conn("root", "a", system("suse"))}, []config.Connection{conn("root", "a", system("arch"))},
			"root@a:22//on suse", 0},
		{"system differs on both sides", nil,
			[]config.Connection{conn("root", "a", system("suse"))}, []config.Connection{conn("root", "a", system("arch"))},
			"root@a:22//on suse", 0},
		{"system dropped by an older version", []config.Connection{conn("root", "a", system("arch"))},
			[]config.Connection{conn("root", "a", system("arch"))}, []config.Connection{conn("root", "a", pw("2"))},
			"root@a:22/2/on arch", 0},
		{"remote deleted, only the system found here", []config.Connection{conn("root", "a", nil)},
			[]config.Connection{conn("root", "a", system("arch"))}, nil,
			"", 0},
		{"local deleted, only the system found remotely", []config.Connection{conn("root", "a", nil)},
			nil, []config.Connection{conn("root", "a", system("arch"))},
			"", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, conflicts := Merge(tc.base, tc.local, tc.remote)
			if labels(got) != tc.want || len(conflicts) != tc.conflicts {
				t.Fatalf("got %q with %d conflicts, want %q with %d", labels(got), len(conflicts), tc.want, tc.conflicts)
			}
		})
	}
}

func TestMergeDoesNotAlias(t *testing.T) {
	remote := []config.Connection{conn("root", "a", hk("X"))}
	got, _ := Merge(nil, nil, remote)
	got[0].HostKey.Fingerprint = "changed"
	if remote[0].HostKey.Fingerprint != "X" {
		t.Fatal("merge result shares memory with its input")
	}
}

// fakeFS behaves like go-fs's conditional PUT: an ETag per version, 412
// when If-Match or If-None-Match does not hold.
type fakeFS struct {
	mu      sync.Mutex
	data    []byte
	version int
	puts    int
	// beforePut runs before a PUT is judged, to simulate another device.
	beforePut func(f *fakeFS)
}

func (f *fakeFS) etag() string { return fmt.Sprintf(`"v%d"`, f.version) }

func (f *fakeFS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer tok" {
		http.Error(w, "no", http.StatusUnauthorized)
		return
	}
	if r.Method == http.MethodPut && f.beforePut != nil {
		hook := f.beforePut
		f.beforePut = nil
		hook(f)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		if f.data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("ETag", f.etag())
		_, _ = w.Write(f.data)
	case http.MethodPut:
		match, none := r.Header.Get("If-Match"), r.Header.Get("If-None-Match")
		if (none == "*" && f.data != nil) || (match != "" && (f.data == nil || match != f.etag())) {
			http.Error(w, "Precondition Failed", http.StatusPreconditionFailed)
			return
		}
		body, _ := io.ReadAll(r.Body)
		f.data, f.version, f.puts = body, f.version+1, f.puts+1
		w.Header().Set("ETag", f.etag())
	}
}

// seed stores conns in the fake as another device would.
func (f *fakeFS) seed(t *testing.T, pass string, conns ...config.Connection) {
	t.Helper()
	plain, _ := config.Marshal(payload{Version: 1, Connections: conns})
	sealed, err := Seal(plain, pass, nil)
	if err != nil {
		t.Fatal(err)
	}
	f.data, f.version = sealed, f.version+1
}

func settings(url string) config.SyncSettings {
	return config.SyncSettings{URL: url + "/go-ssh/config.sync", Token: "tok"}
}

func TestSyncFirstUploadThenMerge(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	s := settings(srv.URL)
	ctx := context.Background()

	a := conn("root", "a", pw("1"))
	res, err := Sync(ctx, s, "secret", []config.Connection{a}, nil, "", nil)
	if err != nil || !res.Uploaded || fs.puts != 1 {
		t.Fatalf("first sync: %+v, %v, puts %d", res, err, fs.puts)
	}

	// a second device with another connection
	b := conn("admin", "b", pw("2"))
	res2, err := Sync(ctx, s, "secret", []config.Connection{b}, nil, "", &State{})
	if err != nil {
		t.Fatal(err)
	}
	if labels(res2.Connections) != "admin@b:22/2 root@a:22/1" || !res2.Uploaded {
		t.Fatalf("second device got %q", labels(res2.Connections))
	}

	// the first device picks it up and has nothing to upload
	res3, err := Sync(ctx, s, "secret", res.Connections, nil, "", res.State)
	if err != nil {
		t.Fatal(err)
	}
	if labels(res3.Connections) != "root@a:22/1 admin@b:22/2" || res3.Uploaded {
		t.Fatalf("first device again: %q uploaded=%v", labels(res3.Connections), res3.Uploaded)
	}
	if res3.State.ETag != fs.etag() {
		t.Fatalf("state etag %s, server %s", res3.State.ETag, fs.etag())
	}
}

func TestMergeView(t *testing.T) {
	for _, tc := range []struct{ base, local, remote, want string }{
		{"", "", "", ""},
		{"", "", "list", "list"},           // set on another device
		{"cards", "list", "cards", "list"}, // changed here
		{"cards", "cards", "list", "list"}, // changed there
		{"list", "cards", "list", "cards"}, // changed here, there unchanged
		{"list", "list", "", "list"},       // remote written by an older version
		{"cards", "list", "", "list"},      // the same, changed here
	} {
		if got := MergeView(tc.base, tc.local, tc.remote); got != tc.want {
			t.Errorf("MergeView(%q, %q, %q) = %q, want %q", tc.base, tc.local, tc.remote, got, tc.want)
		}
	}
}

func TestSyncView(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	s := settings(srv.URL)
	ctx := context.Background()

	// A file of an older version has no view: the local one is uploaded.
	fs.seed(t, "secret", conn("root", "a", nil))
	res, err := Sync(ctx, s, "secret", nil, nil, config.ViewList, nil)
	if err != nil || res.View != config.ViewList || !res.Uploaded || res.State.BaseView != config.ViewList {
		t.Fatalf("first sync: %+v, %v", res, err)
	}

	// Another device takes it over and has nothing to upload.
	res2, err := Sync(ctx, s, "secret", res.Connections, nil, "", &State{})
	if err != nil || res2.View != config.ViewList || res2.Uploaded {
		t.Fatalf("second device: %+v, %v", res2, err)
	}

	// It switches back to cards; the first device follows.
	res3, err := Sync(ctx, s, "secret", res2.Connections, nil, config.ViewCards, res2.State)
	if err != nil || res3.View != config.ViewCards || !res3.Uploaded {
		t.Fatalf("switch: %+v, %v", res3, err)
	}
	res4, err := Sync(ctx, s, "secret", res.Connections, nil, config.ViewList, res.State)
	if err != nil || res4.View != config.ViewCards || res4.Uploaded {
		t.Fatalf("first device again: %+v, %v", res4, err)
	}
}

func TestSyncRetriesOnConflict(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	s := settings(srv.URL)
	fs.seed(t, "secret", conn("root", "a", pw("1")))
	fs.beforePut = func(f *fakeFS) {
		// another device writes between our GET and PUT
		f.seed(t, "secret", conn("root", "a", pw("1")), conn("root", "c", pw("3")))
	}
	res, err := Sync(context.Background(), s, "secret", []config.Connection{conn("root", "b", pw("2"))}, nil, "", &State{})
	if err != nil {
		t.Fatal(err)
	}
	if got := labels(res.Connections); got != "root@b:22/2 root@a:22/1 root@c:22/3" {
		t.Fatalf("got %q", got)
	}
}

func TestSyncWrongPassphraseLeavesRemote(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	fs.seed(t, "other", conn("root", "a", pw("1")))
	before := bytes.Clone(fs.data)
	_, err := Sync(context.Background(), settings(srv.URL), "secret", []config.Connection{conn("root", "b", nil)}, nil, "", nil)
	if !errors.Is(err, ErrDecrypt) {
		t.Fatalf("err = %v", err)
	}
	if fs.puts != 0 || !bytes.Equal(fs.data, before) {
		t.Fatal("remote written despite a wrong passphrase")
	}
}

func TestSyncBadToken(t *testing.T) {
	srv := httptest.NewServer(&fakeFS{})
	defer srv.Close()
	s := settings(srv.URL)
	s.Token = "nope"
	if _, err := Sync(context.Background(), s, "secret", nil, nil, "", nil); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v", err)
	}
}

func TestClientRefusesPlainHTTP(t *testing.T) {
	for url, ok := range map[string]bool{
		"http://example.com/a":    false,
		"http://127.0.0.1:8080/a": true,
		"http://localhost/a":      true,
		"https://example.com/a":   true,
		"https://example.com/":    false,
		"ftp://example.com/a":     false,
	} {
		_, err := newClient(config.SyncSettings{URL: url})
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", url, err)
		}
	}
	if _, err := newClient(config.SyncSettings{URL: "https://x/a", CertSHA256: "zz"}); err == nil {
		t.Error("bad pin accepted")
	}
	pin := strings.Repeat("AB:", 31) + "AB"
	if _, err := newClient(config.SyncSettings{URL: "https://x/a", CertSHA256: pin}); err != nil {
		t.Errorf("colon pin refused: %v", err)
	}
}

func TestCertPin(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewTLSServer(fs)
	defer srv.Close()
	s := settings(srv.URL)
	// without a pin the self-signed test certificate is not trusted
	if _, err := Sync(context.Background(), s, "secret", nil, nil, "", nil); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
	s.CertSHA256 = fmt.Sprintf("%x", sha256Sum(srv.Certificate().Raw))
	if _, err := Sync(context.Background(), s, "secret", nil, nil, "", nil); err != nil {
		t.Fatalf("pinned certificate refused: %v", err)
	}
	s.CertSHA256 = strings.Repeat("00", 32)
	if _, err := Sync(context.Background(), s, "secret", nil, nil, "", nil); err == nil {
		t.Fatal("wrong pin accepted")
	}
}

func TestSyncRekeysWithLegacyPassphrase(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	fs.seed(t, "old", conn("root", "a", pw("1")))
	s := settings(srv.URL)
	s.LegacyPassphrases = []string{"older", "old"}
	local := []config.Connection{conn("root", "a", pw("1"))}
	res, err := Sync(context.Background(), s, "secret", local, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Uploaded || !res.Rekeyed || fs.puts != 1 {
		t.Fatalf("not rekeyed: %+v puts %d", res, fs.puts)
	}
	if _, _, err := Open(fs.data, "secret"); err != nil {
		t.Fatalf("remote does not open with the new password: %v", err)
	}
	if _, _, err := Open(fs.data, "old"); !errors.Is(err, ErrDecrypt) {
		t.Fatal("remote still opens with the old passphrase")
	}
	// again: the file opens with the password, nothing to upload
	res, err = Sync(context.Background(), s, "secret", res.Connections, nil, "", res.State)
	if err != nil || res.Uploaded || res.Rekeyed {
		t.Fatalf("second sync: %+v %v", res, err)
	}
}

func TestSyncWrongLegacyLeavesRemote(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	fs.seed(t, "other", conn("root", "a", pw("1")))
	before := bytes.Clone(fs.data)
	s := settings(srv.URL)
	s.LegacyPassphrases = []string{"old"}
	_, err := Sync(context.Background(), s, "secret", nil, nil, "", nil)
	if !errors.Is(err, ErrDecrypt) || fs.puts != 0 || !bytes.Equal(fs.data, before) {
		t.Fatalf("err %v, puts %d", err, fs.puts)
	}
}

func testStore(t *testing.T) *config.Store {
	t.Helper()
	s, err := config.NewStore(filepath.Join(t.TempDir(), config.FileName), "secret")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestStateRoundTrip(t *testing.T) {
	store := testStore(t)
	p := StatePath(store.Path)
	st, err := LoadState(p, store)
	if err != nil || st.URL != "" {
		t.Fatalf("missing state: %+v %v", st, err)
	}
	want := &State{URL: "u", ETag: `"1"`, Base: []config.Connection{conn("root", "a", hk("X"))}}
	if err := SaveState(p, store, want); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(p); bytes.Contains(data, []byte("root")) {
		t.Fatal("state not encrypted")
	}
	got, err := LoadState(p, store)
	if err != nil || got.ETag != want.ETag || !SameSet(got.Base, want.Base) {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestMigrateState(t *testing.T) {
	store := testStore(t)
	legacy := LegacyStatePath(store.Path)
	os.WriteFile(legacy, []byte("url: u\netag: '\"1\"'\nbase:\n  - host: a\n    user: root\n"), 0o600)
	if err := MigrateState(store); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatal("plaintext state kept")
	}
	got, err := LoadState(StatePath(store.Path), store)
	if err != nil || got.URL != "u" || len(got.Base) != 1 || got.Base[0].Port != 22 {
		t.Fatalf("got %+v %v", got, err)
	}
	if err := MigrateState(store); err != nil {
		t.Fatalf("nothing to migrate: %v", err)
	}
}

func sha256Sum(b []byte) [32]byte { return sha256.Sum256(b) }

func TestMergeSerial(t *testing.T) {
	c := func(dev string, baud int, alias string) config.SerialConnection {
		return config.SerialConnection{Device: dev, Baud: baud, Alias: alias, DataBits: 8, Parity: "N", StopBits: 1}
	}
	base := []config.SerialConnection{c("a", 9600, ""), c("b", 9600, ""), c("c", 9600, ""), c("d", 9600, "")}
	local := []config.SerialConnection{c("a", 115200, ""), c("c", 9600, ""), c("d", 1200, "x")}
	remote := []config.SerialConnection{c("a", 9600, "A"), c("b", 9600, ""), c("d", 2400, "x"), c("e", 300, "")}
	got, conflicts := MergeSerial(base, local, remote)
	// a: both changes, b: deleted here, c: deleted there, d: conflict, e: new
	want := []config.SerialConnection{c("a", 115200, "A"), c("d", 1200, "x"), c("e", 300, "")}
	if !slices.Equal(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if len(conflicts) != 1 || conflicts[0].Label != "x" || !slices.Equal(conflicts[0].Fields, []string{"baud rate"}) {
		t.Errorf("conflicts %+v", conflicts)
	}
}

func TestSyncSerial(t *testing.T) {
	fs := &fakeFS{}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	s := settings(srv.URL)
	ctx := context.Background()
	list := []config.SerialConnection{{Device: "usb:1", Baud: 9600, DataBits: 8, Parity: "N", StopBits: 1}}

	res, err := Sync(ctx, s, "secret", nil, list, "", nil)
	if err != nil || !res.Uploaded || !SameSerial(res.State.BaseSerial, list) {
		t.Fatalf("first sync: %+v, %v", res, err)
	}
	res2, err := Sync(ctx, s, "secret", nil, nil, "", &State{})
	if err != nil || res2.Uploaded || !SameSerial(res2.Serial, list) {
		t.Fatalf("second device: %+v, %v", res2, err)
	}

	// An older version writes the file without them: they are put back.
	fs.seed(t, "secret", conn("root", "a", nil))
	res, err = Sync(ctx, s, "secret", nil, res.Serial, "", res.State)
	if err != nil || !res.Uploaded || !SameSerial(res.Serial, list) || len(res.Connections) != 1 {
		t.Fatalf("after an older version: %+v, %v", res, err)
	}

	// Deleting the last one reaches the other device.
	res, err = Sync(ctx, s, "secret", res.Connections, nil, "", res.State)
	if err != nil || !res.Uploaded || len(res.Serial) != 0 {
		t.Fatalf("delete: %+v, %v", res, err)
	}
	res2, err = Sync(ctx, s, "secret", nil, res2.Serial, "", res2.State)
	if err != nil || len(res2.Serial) != 0 || res2.Uploaded {
		t.Fatalf("second device after delete: %+v, %v", res2, err)
	}
}

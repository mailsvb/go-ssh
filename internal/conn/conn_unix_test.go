//go:build !windows

package conn

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go-ssh/internal/remotefs"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/sshclient/sshtest"
	"go-ssh/internal/transfer"
)

func dial(t *testing.T, srv *sshtest.Server, pw string) *Conn {
	t.Helper()
	p := sshclient.Params{Host: "127.0.0.1", Port: srv.Port, User: sshtest.User, Password: pw}
	c, err := sshclient.Dial(context.Background(), p, func(sshclient.HostKeyRequest) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	cn := New(c, Login{User: sshtest.User, Password: pw})
	t.Cleanup(cn.Close)
	return cn
}

func runParallel(t *testing.T, n int, f func(i int) error) {
	t.Helper()
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(i); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}

func TestExecStaysWithinBudget(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", LocalShell: true})
	cn := dial(t, srv, "pw")
	runParallel(t, 3*DefaultBudget, func(i int) error {
		var out bytes.Buffer
		if err := cn.Exec(context.Background(), "sleep 0.1; echo "+strconv.Itoa(i), nil, &out); err != nil {
			return err
		}
		if strings.TrimSpace(out.String()) != strconv.Itoa(i) {
			return errors.New("wrong output " + out.String())
		}
		return nil
	})
	if p := srv.Peak(); p > DefaultBudget || p < 2 {
		t.Errorf("peak %d channels, budget %d", p, DefaultBudget)
	}
}

func TestRefusedChannelLowersBudget(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", LocalShell: true, MaxSessions: 3})
	cn := dial(t, srv, "pw")
	sh, err := cn.Shell(80, 24, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	runParallel(t, 10, func(int) error {
		return cn.Exec(context.Background(), "sleep 0.1", nil, io.Discard)
	})
	if srv.Refused() == 0 {
		t.Error("the server never refused a channel; the test proves nothing")
	}
	if l := cn.budget.Limit(); l != 2 {
		t.Errorf("limit = %d, want 2", l)
	}
}

func TestRefusedWithNothingOpenFails(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", LocalShell: true, MaxSessions: 1})
	cn := dial(t, srv, "pw")
	sh, err := cn.Shell(80, 24, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cn.Exec(ctx, "true", nil, io.Discard); !isRefused(err) {
		t.Fatalf("err = %v", err)
	}
}

func testRoundTrip(t *testing.T, fs transfer.RemoteFS, p, data string) {
	t.Helper()
	ctx := context.Background()
	if err := transfer.WriteFile(ctx, fs, p, []byte(data)); err != nil {
		t.Fatal(err)
	}
	got, err := transfer.ReadFile(ctx, fs, p, 1<<20)
	if err != nil || string(got) != data {
		t.Fatalf("read %q, %v", got, err)
	}
}

func TestFS(t *testing.T) {
	for _, withSFTP := range []bool{true, false} {
		srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", LocalShell: true, SFTP: withSFTP})
		cn := dial(t, srv, "pw")
		fs, err := cn.FS(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		want := map[bool]string{true: "sftp", false: "shell"}[withSFTP]
		if fs.Method() != want {
			t.Errorf("method %q, want %q", fs.Method(), want)
		}
		testRoundTrip(t, fs, filepath.Join(t.TempDir(), "f"), "hello\n")
	}
}

func TestDoneWhenConnectionDrops(t *testing.T) {
	srv := sshtest.New(t, "pw")
	cn := dial(t, srv, "pw")
	srv.DropAll()
	select {
	case <-cn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Done not closed")
	}
}

func TestCloseEndsServices(t *testing.T) {
	srv := sshtest.NewWith(t, sshtest.Options{Password: "pw", SFTP: true})
	cn := dial(t, srv, "pw")
	if _, err := cn.FS(context.Background()); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cn.Exec(context.Background(), "hang", nil, io.Discard) }()
	time.Sleep(50 * time.Millisecond)
	cn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Error("Exec should fail after Close")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Exec did not end after Close")
	}
	if _, err := cn.FS(context.Background()); !errors.Is(err, ErrClosed) {
		t.Errorf("FS after Close: %v", err)
	}
}

// rootServer is a test server whose commands run locally with the fake
// sudo first on PATH, wanting password pw.
func rootServer(t *testing.T, pw string) *sshtest.Server {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte(fakeSudo), 0o755); err != nil {
		t.Fatal(err)
	}
	return sshtest.NewWith(t, sshtest.Options{
		Password:   "login",
		LocalShell: true,
		Env:        []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "FAKE_SUDO_PW=" + pw},
	})
}

// localSFTPServer returns the local sftp-server, skipping the test if
// there is none.
func localSFTPServer(t *testing.T) string {
	t.Helper()
	for _, p := range sftpServerPaths {
		if fi, err := os.Stat(p); err == nil && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	t.Skip("no local sftp-server")
	return ""
}

// noSSHDConfig points the sftp-server lookup at an empty directory.
func noSSHDConfig(t *testing.T) string {
	t.Helper()
	old := sshdConfigDir
	sshdConfigDir = t.TempDir()
	t.Cleanup(func() { sshdConfigDir = old })
	return sshdConfigDir
}

func TestRootSFTP(t *testing.T) {
	localSFTPServer(t)
	noSSHDConfig(t)
	cn := dial(t, rootServer(t, "root pw"), "login")
	r := cn.Root()
	ctx := context.Background()
	if _, err := r.FS(ctx); !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("FS while locked: %v", err)
	}
	if err := r.Unlock(ctx, ""); !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("Unlock without password: %v", err)
	}
	if err := r.Unlock(ctx, "login"); !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("Unlock with the login password: %v", err)
	}
	if err := r.Unlock(ctx, "root pw"); err != nil {
		t.Fatal(err)
	}
	fs, err := r.FS(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fs.Method() != "sftp" || r.Method() != "sftp" {
		t.Fatalf("method %q", fs.Method())
	}
	// Data that looks like the password or the marker arrives unchanged.
	testRoundTrip(t, fs, filepath.Join(t.TempDir(), "f"), "root pw\ngossh-0000\nend")
	again, err := r.FS(ctx)
	if err != nil || again != fs {
		t.Errorf("FS not kept: %v", err)
	}

	r.Lock()
	if r.Method() != "" {
		t.Error("Lock should end root file access")
	}
}

func TestRootSFTPConfiguredPath(t *testing.T) {
	server := localSFTPServer(t)
	dir := noSSHDConfig(t)
	custom := filepath.Join(t.TempDir(), "my-sftp-server")
	if err := os.Symlink(server, custom); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "sshd_config"), []byte("Port 22\nSubsystem\tsftp\t"+custom+" -l INFO\n"), 0o644)
	cn := dial(t, rootServer(t, ""), "login")
	r := cn.Root()
	if err := r.Unlock(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FS(context.Background()); err != nil || r.Method() != "sftp" {
		t.Fatalf("FS: %v, method %q", err, r.Method())
	}
	if r.server != custom {
		t.Errorf("server %q, want %q", r.server, custom)
	}
}

func TestRootFallsBackToShell(t *testing.T) {
	noSSHDConfig(t)
	old := sftpServerPaths
	sftpServerPaths = []string{"/nonexistent/sftp-server"}
	t.Cleanup(func() { sftpServerPaths = old })

	cn := dial(t, rootServer(t, "pw"), "login")
	r := cn.Root()
	ctx := context.Background()
	if err := r.Unlock(ctx, "pw"); err != nil {
		t.Fatal(err)
	}
	fs, err := r.FS(ctx)
	if err != nil || fs.Method() != "shell" {
		t.Fatalf("FS: %v", err)
	}
	testRoundTrip(t, fs, filepath.Join(t.TempDir(), "f"), "pw\nshell\n")
	if _, err := r.CWD(ctx, os.Getpid()); !errors.Is(err, ErrUnsupported) {
		t.Errorf("CWD: %v", err)
	}
	if _, _, err := r.List(ctx, "/", 0); !errors.Is(err, ErrUnsupported) {
		t.Errorf("List: %v", err)
	}
}

func TestRootCWDAndList(t *testing.T) {
	localSFTPServer(t)
	noSSHDConfig(t)
	cn := dial(t, rootServer(t, ""), "login")
	r := cn.Root()
	ctx := context.Background()
	if err := r.Unlock(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := r.FS(ctx); err != nil {
		t.Fatal(err)
	}

	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.Mkdir(filepath.Join(dir, "sub"), 0o755))
	must(os.WriteFile(filepath.Join(dir, ".hidden"), nil, 0o644))
	must(os.WriteFile(filepath.Join(dir, "run.sh"), nil, 0o755))
	must(os.Symlink("sub", filepath.Join(dir, "tosub")))
	must(os.Symlink("nowhere", filepath.Join(dir, "dangling")))
	must(os.Symlink("run.sh", filepath.Join(dir, "torun")))

	// A stand-in for /proc: <pid>/cwd is a link to the directory.
	proc := t.TempDir()
	must(os.MkdirAll(filepath.Join(proc, "42"), 0o755))
	must(os.Symlink(dir, filepath.Join(proc, "42", "cwd")))
	old := procDir
	procDir = proc
	t.Cleanup(func() { procDir = old })

	got, err := r.CWD(ctx, 42)
	if err != nil || got != dir {
		t.Fatalf("CWD = %q, %v", got, err)
	}
	if _, err := r.CWD(ctx, 43); err == nil {
		t.Error("CWD of a missing process should fail")
	}

	es, truncated, err := r.List(ctx, dir, 0)
	if err != nil || truncated {
		t.Fatal(err, truncated)
	}
	want := []remotefs.Entry{
		{Name: "sub", Kind: remotefs.KindDir, Writable: true},
		{Name: "tosub", Kind: remotefs.KindLinkDir, Writable: true},
		{Name: ".hidden", Kind: remotefs.KindFile, Writable: true},
		{Name: "dangling", Kind: remotefs.KindLink},
		{Name: "run.sh", Kind: remotefs.KindExec, Writable: true},
		{Name: "torun", Kind: remotefs.KindLink, Writable: true},
	}
	if len(es) != len(want) {
		t.Fatalf("entries %+v", es)
	}
	for i := range want {
		if es[i] != want[i] {
			t.Errorf("entry %d = %+v, want %+v", i, es[i], want[i])
		}
	}
	if es, truncated, _ := r.List(ctx, dir, 2); len(es) != 2 || !truncated {
		t.Errorf("max 2: %d entries, truncated %v", len(es), truncated)
	}

	var de *remotefs.DirError
	if _, _, err := r.List(ctx, filepath.Join(dir, "gone"), 0); !errors.As(err, &de) || de.Reason != "missing" {
		t.Errorf("missing dir: %v", err)
	}
	if _, _, err := r.List(ctx, filepath.Join(dir, "run.sh"), 0); !errors.As(err, &de) || de.Reason != "missing" {
		t.Errorf("file as dir: %v", err)
	}
}

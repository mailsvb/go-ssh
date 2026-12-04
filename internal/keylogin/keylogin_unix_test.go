//go:build !windows

package keylogin

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localExec runs commands with the local /bin/sh and HOME set to home,
// standing in for a server.
type localExec struct{ home string }

func (l localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Env = append(os.Environ(), "HOME="+l.home)
	var stderr bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, &stderr
	if err := c.Run(); err != nil {
		return &execErr{err, strings.TrimSpace(stderr.String())}
	}
	return nil
}

type execErr struct {
	err error
	msg string
}

func (e *execErr) Error() string { return e.err.Error() + ": " + e.msg }

const (
	key1 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOne go-ssh alice@host 2026-12-03"
	key2 = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITwo other"
)

func TestScriptsHaveNoSingleQuotes(t *testing.T) {
	for _, s := range []string{probeScript, installScript, removeScript} {
		if strings.Contains(s, "'") {
			t.Fatalf("script contains a single quote:\n%s", s)
		}
	}
}

func TestProbe(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	if err := Probe(ctx, localExec{home}); err != nil {
		t.Fatalf("fresh home: %v", err)
	}
	if err := Probe(ctx, localExec{filepath.Join(home, "missing")}); err == nil || !strings.Contains(err.Error(), "no home") {
		t.Fatalf("missing home: %v", err)
	}
	if os.Getuid() == 0 {
		t.Skip("root ignores permissions")
	}
	os.Chmod(home, 0o500)
	defer os.Chmod(home, 0o700)
	if err := Probe(ctx, localExec{home}); err == nil || !strings.Contains(err.Error(), "not writable") {
		t.Fatalf("read-only home: %v", err)
	}
}

func TestInstallAndRemove(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	ex := localExec{home}
	if err := Install(ctx, ex, key1); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".ssh")
	file := filepath.Join(dir, "authorized_keys")
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("~/.ssh: %v %v", st.Mode(), err)
	}
	if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("authorized_keys: %v %v", st.Mode(), err)
	}
	if got := read(t, file); got != key1+"\n" {
		t.Fatalf("after install: %q", got)
	}
	// Installing again changes nothing.
	if err := Install(ctx, ex, key1); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != key1+"\n" {
		t.Fatalf("after second install: %q", got)
	}
	if err := Probe(ctx, ex); err != nil {
		t.Fatalf("probe with existing file: %v", err)
	}

	// A file without a final line break gets one before the new key.
	os.WriteFile(file, []byte(key2), 0o600)
	if err := Install(ctx, ex, key1); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != key2+"\n"+key1+"\n" {
		t.Fatalf("after append: %q", got)
	}

	if err := Remove(ctx, ex, key1); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != key2+"\n" {
		t.Fatalf("after remove: %q", got)
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode after remove: %v", st.Mode())
	}
	// Removing the last key leaves an empty file.
	if err := Remove(ctx, ex, key2); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file); got != "" {
		t.Fatalf("after removing all: %q", got)
	}
	if _, err := os.Stat(file + ".go-ssh-tmp"); !os.IsNotExist(err) {
		t.Fatalf("temp file left: %v", err)
	}
}

func TestBadLine(t *testing.T) {
	if err := Install(context.Background(), localExec{t.TempDir()}, "a\nb"); err == nil {
		t.Fatal("multi-line key accepted")
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

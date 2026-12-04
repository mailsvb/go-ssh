//go:build !windows

package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/pkg/sftp"

	"go-ssh/internal/remotefs"
)

// localExec runs commands with the local /bin/sh, standing in for a server.
type localExec struct{}

func (localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Stdin, c.Stdout = stdin, stdout
	return c.Run()
}

func TestShell(t *testing.T) { testFS(t, Shell{Ex: localExec{}}) }

func TestShellReadWriteFile(t *testing.T) { testReadWriteFile(t, Shell{Ex: localExec{}}) }

func TestShellQuotesNames(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	fs := Shell{Ex: localExec{}}
	name := dir + "/it's a \"file\" $(touch x); `y`"
	if err := Upload(ctx, fs, stringsReader("hi"), 2, name, nil); err != nil {
		t.Fatal(err)
	}
	if info, err := fs.Stat(ctx, name); err != nil || info.Size != 2 {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
}

func stringsReader(s string) io.Reader { return &sr{s: s} }

type sr struct{ s string }

func (r *sr) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	n := copy(p, r.s)
	r.s = r.s[n:]
	return n, nil
}

// noSFTP is a connection whose server refuses the sftp subsystem.
type noSFTP struct{ localExec }

func (noSFTP) SFTP() (*sftp.Client, error) { return nil, errors.New("subsystem request failed") }

func TestSessionFallsBackToShell(t *testing.T) {
	s := NewSession(noSFTP{})
	defer s.Close()
	fs, err := s.FS(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.(Shell); !ok {
		t.Fatalf("FS = %T, want Shell", fs)
	}
	testFS(t, fs)
}

// TestShellViaSudoKeepsFile saves a file through a stand-in sudo that wants
// a password: the content is replaced in place, so the inode, owner, group
// and permission bits stay, and the password is not written.
func TestShellViaSudoKeepsFile(t *testing.T) {
	bin := t.TempDir()
	fake := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case $1 in -p) shift ;; --) shift; break ;; esac; shift; done\n" +
		"IFS= read -r got; [ \"$got\" = pw ] || { echo 'sudo: 1 incorrect password attempt' >&2; exit 1; }\nexec \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	ctx := context.Background()
	sudo := remotefs.NewSudo(localExec{})
	if err := sudo.Unlock(ctx, "pw"); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "conf")
	if err := os.WriteFile(p, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, 0o640); err != nil {
		t.Fatal(err)
	}
	before, _ := os.Stat(p)

	fs := Shell{Ex: sudo}
	if err := WriteFile(ctx, fs, p, []byte("new\ncontent\n")); err != nil {
		t.Fatal(err)
	}
	got, err := ReadFile(ctx, fs, p, 1<<20)
	if err != nil || string(got) != "new\ncontent\n" {
		t.Fatalf("ReadFile = %q, %v", got, err)
	}
	after, _ := os.Stat(p)
	if !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Errorf("file replaced: mode %v -> %v, same inode %v", before.Mode(), after.Mode(), os.SameFile(before, after))
	}
	bs, as := before.Sys().(*syscall.Stat_t), after.Sys().(*syscall.Stat_t)
	if bs.Uid != as.Uid || bs.Gid != as.Gid {
		t.Errorf("owner %d:%d -> %d:%d", bs.Uid, bs.Gid, as.Uid, as.Gid)
	}
}

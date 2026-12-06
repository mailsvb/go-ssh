//go:build !windows

package conn

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"go-ssh/internal/remotefs"
	"go-ssh/internal/transfer"
)

// fakeSudo is a sudo stand-in: it understands -n -S -p -k --, wants the
// password FAKE_SUDO_PW (none when empty) and reads it from stdin with -S,
// unless FAKE_SUDO_CACHED is set, like sudo with cached credentials.
const fakeSudo = `#!/bin/sh
mode=n
while [ $# -gt 0 ]; do
	case $1 in
	-n) mode=n ;;
	-S) mode=S ;;
	-k) ;;
	-p) shift ;;
	--) shift; break ;;
	esac
	shift
done
if [ -n "$FAKE_SUDO_PW" ] && [ -z "$FAKE_SUDO_CACHED" ]; then
	if [ "$mode" = n ]; then echo "sudo: a password is required" >&2; exit 1; fi
	IFS= read -r got || got=
	if [ "$got" != "$FAKE_SUDO_PW" ]; then
		echo "Sorry, try again." >&2
		echo "sudo: 1 incorrect password attempt" >&2
		exit 1
	fi
fi
SUDO_UID=$(id -u) exec "$@"
`

// sudoExec runs commands with the local /bin/sh and the fake sudo first on
// PATH. Like sshclient.Client, a failing command's error carries stderr.
type sudoExec struct {
	bin    string
	pw     string
	cached bool
}

func newSudoExec(t *testing.T, pw string) *sudoExec {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "sudo"), []byte(fakeSudo), 0o755); err != nil {
		t.Fatal(err)
	}
	return &sudoExec{bin: bin, pw: pw}
}

func (s *sudoExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Env = append(os.Environ(), "PATH="+s.bin+":"+os.Getenv("PATH"), "FAKE_SUDO_PW="+s.pw)
	if s.cached {
		c.Env = append(c.Env, "FAKE_SUDO_CACHED=1")
	}
	var stderr bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, &stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

const writeCmd = `exec /bin/sh -c 'exec cat > "$1"' sh `

func sudoWrite(t *testing.T, s *Sudo, p, data string) error {
	t.Helper()
	return s.Exec(context.Background(), writeCmd+remotefs.ShellQuote(p), strings.NewReader(data), io.Discard)
}

func checkFile(t *testing.T, p, want string) {
	t.Helper()
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}

func TestSudoWithoutPassword(t *testing.T) {
	ex := newSudoExec(t, "")
	s := NewSudo(ex)
	ctx := context.Background()
	if s.Ready() {
		t.Fatal("ready before Unlock")
	}
	if err := s.Exec(ctx, "true", nil, io.Discard); !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("locked Exec: %v", err)
	}
	if err := s.Unlock(ctx, ""); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "f")
	data := "line 1\nline 2 with 'quotes' and $(dollar)\n"
	if err := sudoWrite(t, s, p, data); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p, data)
	var out bytes.Buffer
	if err := s.Exec(ctx, "echo hi", nil, &out); err != nil || out.String() != "hi\n" {
		t.Fatalf("echo: %q, %v", out.String(), err)
	}
}

func TestSudoPassword(t *testing.T) {
	ex := newSudoExec(t, "s3cret pass")
	s := NewSudo(ex)
	ctx := context.Background()
	if err := s.Unlock(ctx, ""); !errors.Is(err, ErrSudoPassword) {
		t.Fatalf("Unlock without password: %v", err)
	}
	if err := s.Unlock(ctx, "wrong"); !errors.Is(err, ErrSudoPassword) || s.Ready() {
		t.Fatalf("Unlock with wrong password: %v", err)
	}
	if err := s.Unlock(ctx, "s3cret pass"); err != nil || !s.Ready() {
		t.Fatalf("Unlock: %v", err)
	}

	// The password never ends up in the data, whether sudo reads it or not.
	p := filepath.Join(t.TempDir(), "f")
	for _, cached := range []bool{false, true} {
		ex.cached = cached
		data := fmt.Sprintf("cached=%v\nsecond line", cached)
		if err := sudoWrite(t, s, p, data); err != nil {
			t.Fatal(err)
		}
		checkFile(t, p, data)
	}
	ex.cached = false
	// Data that looks like the marker or the password is copied as is.
	data := "s3cret pass\ngossh-0000\n"
	if err := sudoWrite(t, s, p, data); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p, data)
	if err := sudoWrite(t, s, p, ""); err != nil {
		t.Fatal(err)
	}
	checkFile(t, p, "")

	// The password changed on the server: sudo locks again, the file stays.
	if err := sudoWrite(t, s, p, "before"); err != nil {
		t.Fatal(err)
	}
	ex.pw = "new"
	err := sudoWrite(t, s, p, "after")
	var se *SudoError
	if !errors.As(err, &se) || !errors.Is(err, ErrSudoPassword) || s.Ready() {
		t.Fatalf("Exec with changed password: %v, ready %v", err, s.Ready())
	}
	checkFile(t, p, "before")
}

func TestSudoCommandErrorIsNotSudoError(t *testing.T) {
	s := NewSudo(newSudoExec(t, ""))
	ctx := context.Background()
	if err := s.Unlock(ctx, ""); err != nil {
		t.Fatal(err)
	}
	err := s.Exec(ctx, `exec /bin/sh -c 'echo "cat: /etc/sudoers: nope" >&2; exit 1'`, nil, io.Discard)
	var se *SudoError
	if err == nil || errors.As(err, &se) || !s.Ready() {
		t.Fatalf("err = %v, ready %v", err, s.Ready())
	}
}

func TestSudoErrors(t *testing.T) {
	for msg, want := range map[string]error{
		"Process exited with status 1: sudo: a password is required":                          ErrSudoPassword,
		"Process exited with status 1: Sorry, try again.\nsudo: 1 incorrect password attempt": ErrSudoPassword,
		"Process exited with status 1: alice is not in the sudoers file.":                     ErrSudoDenied,
		"Process exited with status 1: Sorry, user alice may not run sudo on host.":           ErrSudoDenied,
		"Process exited with status 127: sh: 1: exec: sudo: not found":                        nil,
		"Process exited with status 1: sudo: sorry, you must have a tty to run sudo":          nil,
		"Process exited with status 1: cat: /etc/sudoers.d/x: Permission denied":              nil,
	} {
		err := sudoError(context.Background(), errors.New(msg))
		var se *SudoError
		isSudo := errors.As(err, &se)
		switch {
		case want != nil && !errors.Is(err, want):
			t.Errorf("%q: got %v, want %v", msg, err, want)
		case want == nil && strings.Contains(msg, "Permission denied") && isSudo:
			t.Errorf("%q: command error taken for a sudo refusal", msg)
		case want == nil && !strings.Contains(msg, "Permission denied") && !isSudo:
			t.Errorf("%q: not recognised as a sudo refusal", msg)
		}
	}
}

func TestProbeThroughSudo(t *testing.T) {
	s := NewSudo(newSudoExec(t, "pw"))
	ctx := context.Background()
	if err := s.Unlock(ctx, "pw"); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	os.Mkdir(filepath.Join(dir, "sub"), 0o755)
	os.WriteFile(filepath.Join(dir, "f"), nil, 0o644)
	res, err := remotefs.Probe(ctx, s, remotefs.Hint{PID: -1, Dir: dir}, remotefs.ModeList, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Dir != dir || !res.Listed || len(res.Entries) != 2 || res.Root {
		t.Errorf("res = %+v", res)
	}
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
	sudo := NewSudo(localExec{})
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

	fs := transfer.Shell{Ex: sudo}
	if err := transfer.WriteFile(ctx, fs, p, []byte("new\ncontent\n")); err != nil {
		t.Fatal(err)
	}
	got, err := transfer.ReadFile(ctx, fs, p, 1<<20)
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

// localExec runs commands with the local /bin/sh.
type localExec struct{}

func (localExec) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	var stderr bytes.Buffer
	c.Stdin, c.Stdout, c.Stderr = stdin, stdout, &stderr
	if err := c.Run(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

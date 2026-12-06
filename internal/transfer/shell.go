package transfer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"go-ssh/internal/remotefs"
)

// Shell transfers files with POSIX shell commands on hidden exec sessions,
// for servers without an SFTP subsystem. Every command runs /bin/sh with a
// fixed script and the paths as arguments, so the user's login shell only
// parses quoted words.
type Shell struct{ Ex remotefs.Execer }

func (s Shell) Method() string { return "shell" }

// run executes script with args via /bin/sh -c.
func (s Shell) run(ctx context.Context, script string, stdin io.Reader, stdout io.Writer, args ...string) error {
	var b strings.Builder
	b.WriteString("exec /bin/sh -c ")
	b.WriteString(remotefs.ShellQuote(script))
	b.WriteString(" sh")
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(remotefs.ShellQuote(a))
	}
	return s.Ex.Exec(ctx, b.String(), stdin, stdout)
}

// statScript prints "n" for a missing path, "d <uid> <gid>" for a folder
// and "f <size|-> <mode> <uid> <gid>" for anything else.
const statScript = `set -f
if [ -d "$1" ]; then
  set -- "$1" $(ls -ldn -- "$1" 2>/dev/null)
  echo "d $4 $5"
elif [ -e "$1" ] || [ -L "$1" ]; then
  p=$1
  set -- "$1" $(ls -ldn -- "$1" 2>/dev/null)
  m=$(printf '%s' "$2" | cut -c1-10)
  if [ -r "$p" ]; then echo "f $(wc -c < "$p" | tr -d ' ') $m $4 $5"; else echo "f - $m $4 $5"; fi
else echo n; fi`

func (s Shell) Stat(ctx context.Context, p string) (Info, error) {
	var out bytes.Buffer
	if err := s.run(ctx, statScript, nil, &out, p); err != nil {
		return Info{}, err
	}
	f := strings.Fields(out.String())
	if len(f) == 0 {
		return Info{}, errors.New("no answer from the server")
	}
	switch f[0] {
	case "d":
		info := Info{Exists: true, IsDir: true}
		parseOwner(&info, f[1:])
		return info, nil
	case "f":
		info := Info{Exists: true, Size: -1}
		if len(f) > 1 {
			if n, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				info.Size = n
			}
		}
		if len(f) > 2 {
			info.Mode = parseLsMode(f[2])
		}
		if len(f) > 3 {
			parseOwner(&info, f[3:])
		}
		return info, nil
	}
	return Info{}, nil
}

// parseOwner reads numeric uid and gid from f[0] and f[1].
func parseOwner(info *Info, f []string) {
	if len(f) < 2 {
		return
	}
	uid, err1 := strconv.Atoi(f[0])
	gid, err2 := strconv.Atoi(f[1])
	if err1 == nil && err2 == nil {
		info.UID, info.GID, info.HasOwner = uid, gid, true
	}
}

func (s Shell) Open(ctx context.Context, p string) (io.ReadCloser, int64, error) {
	info, err := s.Stat(ctx, p)
	switch {
	case err != nil:
		return nil, 0, err
	case !info.Exists:
		return nil, 0, os.ErrNotExist
	case info.IsDir:
		return nil, 0, errors.New("is a folder")
	}
	ctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(shellError(s.run(ctx, `exec cat -- "$1"`, nil, pw, p)))
	}()
	return &shellReader{PipeReader: pr, cancel: cancel}, info.Size, nil
}

type shellReader struct {
	*io.PipeReader
	cancel context.CancelFunc
}

func (r *shellReader) Close() error {
	r.cancel()
	return r.PipeReader.Close()
}

func (s Shell) Create(ctx context.Context, p string) (io.WriteCloser, error) {
	ctx, cancel := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	w := &shellWriter{PipeWriter: pw, cancel: cancel, done: make(chan error, 1)}
	go func() {
		err := s.run(ctx, `exec cat > "$1"`, pr, nil, p)
		pr.CloseWithError(errors.Join(shellError(err), errors.New("upload stopped")))
		w.done <- shellError(err)
	}()
	return w, nil
}

// shellWriter feeds cat's stdin; Close waits for cat to exit.
type shellWriter struct {
	*io.PipeWriter
	cancel context.CancelFunc
	done   chan error
}

func (w *shellWriter) Close() error {
	w.PipeWriter.Close()
	err := <-w.done
	w.cancel()
	return err
}

func (s Shell) Rename(ctx context.Context, oldp, newp string) error {
	return shellError(s.run(ctx, `exec mv -f -- "$1" "$2"`, nil, nil, oldp, newp))
}

func (s Shell) Remove(ctx context.Context, p string) error {
	return shellError(s.run(ctx, `exec rm -f -- "$1"`, nil, nil, p))
}

func (s Shell) Chmod(ctx context.Context, p string, mode os.FileMode) error {
	return shellError(s.run(ctx, `exec chmod "$1" "$2"`, nil, nil, fmt.Sprintf("%o", mode.Perm()), p))
}

func (s Shell) Chown(ctx context.Context, p string, uid, gid int) error {
	return shellError(s.run(ctx, `exec chown "$1" "$2"`, nil, nil, fmt.Sprintf("%d:%d", uid, gid), p))
}

// parseLsMode reads the permission bits from the mode column of ls -l
// ("-rwxr-x--x"); setuid/setgid/sticky are left out.
func parseLsMode(s string) os.FileMode {
	if len(s) < 10 {
		return 0
	}
	var m os.FileMode
	for i, c := range s[1:10] {
		switch c {
		case 'r', 'w', 'x', 's', 't':
			m |= 1 << (8 - i)
		case '-', 'S', 'T':
		default:
			return 0
		}
	}
	return m
}

// shellError maps "Permission denied" in a command's stderr to
// os.ErrPermission, keeping the message.
func shellError(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Permission denied"):
		return &os.PathError{Op: "write", Path: "", Err: os.ErrPermission}
	case strings.Contains(msg, "No such file"):
		return &os.PathError{Op: "open", Path: "", Err: os.ErrNotExist}
	}
	return err
}

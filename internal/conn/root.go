package conn

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"

	"go-ssh/internal/remotefs"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/transfer"
)

// ErrUnsupported is returned by Root.CWD and Root.List when root file
// access is not SFTP; use a probe through Root.Exec instead.
var ErrUnsupported = errors.New("needs root SFTP")

// Where sftp-server is looked for; variables for tests.
var (
	sshdConfigDir   = "/etc/ssh"
	sftpServerPaths = []string{
		"/usr/lib/openssh/sftp-server",     // Debian, Ubuntu
		"/usr/libexec/openssh/sftp-server", // RHEL, Fedora
		"/usr/lib/ssh/sftp-server",         // Arch, SUSE
		"/usr/libexec/sftp-server",         // macOS, FreeBSD
		"/usr/lib/sftp-server",
		"/usr/libexec/ssh/sftp-server",
	}
	procDir = "/proc"
)

// Root works as root on the server through sudo, on hidden sessions of the
// login user. File access prefers an sftp-server started through sudo (one
// sudo call for the whole session) and falls back to shell commands
// through sudo. It is safe for concurrent use.
type Root struct {
	cn   *Conn
	sudo *Sudo

	mu     sync.Mutex
	fs     transfer.RemoteFS // nil until FS
	sc     *sftp.Client      // behind fs when it is SFTP
	noSFTP bool              // root SFTP failed; shell commands until Lock
	server string            // sftp-server path once looked up, "-" if none
	closed bool
}

func newRoot(cn *Conn) *Root { return &Root{cn: cn, sudo: NewSudo(cn)} }

// Ready reports whether Unlock succeeded and sudo has not refused since.
func (r *Root) Ready() bool { return r.sudo.Ready() }

// Unlock checks that sudo works: without a password when pw is empty,
// otherwise with pw, which is then kept in memory for later commands.
func (r *Root) Unlock(ctx context.Context, pw string) error { return r.sudo.Unlock(ctx, pw) }

// Lock forgets the password and ends root file access.
func (r *Root) Lock() {
	r.sudo.Lock()
	r.mu.Lock()
	sc := r.sc
	r.fs, r.sc, r.noSFTP = nil, nil, false
	r.mu.Unlock()
	if sc != nil {
		sc.Close()
	}
}

// Exec runs cmd as root; see Sudo.Exec.
func (r *Root) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	return r.sudo.Exec(ctx, cmd, stdin, stdout)
}

// Method names the root file access in use: "sftp", "shell", or "" when
// FS has not been opened yet.
func (r *Root) Method() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fs == nil {
		return ""
	}
	return r.fs.Method()
}

// FS returns file access as root. The first call starts sftp-server through
// sudo; if that is not possible it uses shell commands through sudo. A
// refusal by sudo is returned as a *SudoError.
func (r *Root) FS(ctx context.Context) (transfer.RemoteFS, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fs != nil {
		return r.fs, nil
	}
	if r.closed {
		return nil, ErrClosed
	}
	if !r.sudo.Ready() {
		return nil, &SudoError{Kind: ErrSudoPassword, Msg: "sudo is locked"}
	}
	if !r.noSFTP {
		sc, err := r.openSFTP(ctx)
		if err == nil {
			r.sc, r.fs = sc, transfer.SFTP{C: sc}
			go func() {
				sc.Wait()
				r.mu.Lock()
				if r.sc == sc {
					r.sc, r.fs = nil, nil
				}
				r.mu.Unlock()
			}()
			return r.fs, nil
		}
		var se *SudoError
		if errors.As(err, &se) || ctx.Err() != nil {
			return nil, err
		}
		r.noSFTP = true
	}
	r.fs = transfer.Shell{Ex: r.sudo}
	return r.fs, nil
}

// handshakeWait bounds how long a failed sftp-server start is given to
// report why before its session is closed.
const handshakeWait = 2 * time.Second

// openSFTP starts sftp-server as root and connects an SFTP client to it.
// The sudo wrapper reads the password and the marker line from stdin, then
// execs sftp-server, which gets the rest of the stream unchanged.
func (r *Root) openSFTP(ctx context.Context) (*sftp.Client, error) {
	server, err := r.sftpServer(ctx)
	if err != nil {
		return nil, err
	}
	if server == "" {
		return nil, errors.New("no sftp-server found")
	}
	w, err := r.sudo.wrap("exec " + remotefs.ShellQuote(server))
	if err != nil {
		return nil, err
	}
	p, err := r.cn.startPipe(ctx, w.line)
	if err != nil {
		return nil, err
	}
	type result struct {
		sc  *sftp.Client
		err error
	}
	res := make(chan result, 1)
	go func() {
		if _, err := io.WriteString(p.Stdin, w.prefix); err != nil {
			res <- result{err: err}
			return
		}
		sc, err := sshclient.SFTPPipe(p.Stdout, p.Stdin)
		res <- result{sc, err}
	}()
	select {
	case x := <-res:
		if x.err == nil {
			// The client owns stdin; closing it ends sftp-server. The
			// session is closed too once the client is done.
			go func() { x.sc.Wait(); p.Close() }()
			return x.sc, nil
		}
		select {
		case <-p.Done():
		case <-time.After(handshakeWait):
		}
		p.Close()
		if perr := p.Err(); perr != nil {
			if err := r.sudo.failed(ctx, w, perr); err != nil {
				return nil, err
			}
		}
		return nil, x.err
	case <-ctx.Done():
		p.Close()
		return nil, ctx.Err()
	}
}

// sftpServer finds the sftp-server program, as the login user: the path
// sshd is configured with, else a list of usual places. "" means none.
func (r *Root) sftpServer(ctx context.Context) (string, error) {
	if r.server != "" {
		return strings.TrimPrefix(r.server, "-"), nil
	}
	var out bytes.Buffer
	if err := r.cn.Exec(ctx, "exec /bin/sh -s", strings.NewReader(findSFTPServerScript()), &out); err != nil {
		return "", err
	}
	p := strings.TrimSpace(out.String())
	if p == "" {
		r.server = "-"
	} else {
		r.server = p
	}
	return p, nil
}

// findSFTPServerScript prints the first executable sftp-server: from the
// sshd configuration (drop-in files first, as sshd uses the first value it
// reads), then from the usual places.
func findSFTPServerScript() string {
	var b strings.Builder
	b.WriteString("d=" + remotefs.ShellQuote(sshdConfigDir) + "\n")
	b.WriteString(`for f in "$d"/sshd_config.d/*.conf "$d"/sshd_config; do
	[ -r "$f" ] || continue
	p=$(awk 'tolower($1) == "subsystem" && $2 == "sftp" { print $3; exit }' "$f" 2>/dev/null)
	case $p in /*) if [ -x "$p" ]; then printf '%s\n' "$p"; exit 0; fi ;; esac
done
for p in`)
	for _, p := range sftpServerPaths {
		b.WriteString(" " + remotefs.ShellQuote(p))
	}
	b.WriteString(`; do
	if [ -x "$p" ]; then printf '%s\n' "$p"; exit 0; fi
done
exit 0
`)
	return b.String()
}

// rootSFTP returns the root SFTP client, or ErrUnsupported.
func (r *Root) rootSFTP() (*sftp.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sc == nil {
		return nil, ErrUnsupported
	}
	return r.sc, nil
}

// CWD returns the working directory of process pid, read as root from
// /proc over root SFTP. It needs a server with /proc and root SFTP open
// (see FS); otherwise it fails, with ErrUnsupported when root SFTP is not
// in use.
func (r *Root) CWD(ctx context.Context, pid int) (string, error) {
	sc, err := r.rootSFTP()
	if err != nil {
		return "", err
	}
	if pid <= 0 {
		return "", errors.New("no process")
	}
	return withCtx(ctx, func() (string, error) {
		d, err := sc.ReadLink(path.Join(procDir, strconv.Itoa(pid), "cwd"))
		if err != nil {
			return "", err
		}
		if !path.IsAbs(d) || strings.HasSuffix(d, " (deleted)") {
			return "", errors.New("directory not available")
		}
		return d, nil
	})
}

// List lists dir as root over root SFTP, like the probe does: the same
// entry kinds, sorted, at most max entries (0: remotefs.MaxEntries). A
// directory that cannot be listed is a *remotefs.DirError.
func (r *Root) List(ctx context.Context, dir string, max int) (entries []remotefs.Entry, truncated bool, err error) {
	sc, err := r.rootSFTP()
	if err != nil {
		return nil, false, err
	}
	if max <= 0 {
		max = remotefs.MaxEntries
	}
	type listing struct {
		es        []remotefs.Entry
		truncated bool
	}
	l, err := withCtx(ctx, func() (listing, error) {
		fis, err := sc.ReadDir(dir)
		if err != nil {
			reason := "unreadable"
			if errors.Is(err, os.ErrNotExist) {
				reason = "missing"
			} else if fi, serr := sc.Stat(dir); serr == nil && !fi.IsDir() {
				reason = "missing"
			}
			return listing{}, &remotefs.DirError{Dir: dir, Reason: reason}
		}
		es := make([]remotefs.Entry, 0, len(fis))
		for _, fi := range fis {
			if fi.Name() == "." || fi.Name() == ".." {
				continue
			}
			es = append(es, entryOf(sc, dir, fi))
		}
		remotefs.Sort(es)
		var l listing
		if len(es) > max {
			es, l.truncated = es[:max], true
		}
		l.es = es
		return l, nil
	})
	return l.es, l.truncated, err
}

// entryOf classifies fi the way the probe script does, for root: every
// entry is writable except a dangling link.
func entryOf(sc *sftp.Client, dir string, fi os.FileInfo) remotefs.Entry {
	e := remotefs.Entry{Name: fi.Name(), Writable: true}
	m := fi.Mode()
	switch {
	case m&os.ModeSymlink != 0:
		e.Kind = remotefs.KindLink
		t, err := sc.Stat(path.Join(dir, fi.Name()))
		if err != nil {
			e.Writable = false
		} else if t.IsDir() {
			e.Kind = remotefs.KindLinkDir
		}
	case m.IsDir():
		e.Kind = remotefs.KindDir
	case m.IsRegular():
		e.Kind = remotefs.KindFile
		if m&0o111 != 0 {
			e.Kind = remotefs.KindExec
		}
	default:
		e.Kind = remotefs.KindOther
	}
	return e
}

// withCtx runs f and returns early when ctx ends. SFTP calls take no
// context; a late result is dropped.
func withCtx[T any](ctx context.Context, f func() (T, error)) (T, error) {
	type result struct {
		v   T
		err error
	}
	ch := make(chan result, 1)
	go func() {
		v, err := f()
		ch <- result{v, err}
	}()
	select {
	case x := <-ch:
		return x.v, x.err
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

// close ends root file access when the connection closes.
func (r *Root) close() {
	r.mu.Lock()
	r.closed = true
	sc := r.sc
	r.fs, r.sc = nil, nil
	r.mu.Unlock()
	if sc != nil {
		sc.Close()
	}
}

// Package conn is the layer between the UI and one SSH connection. A Conn
// owns the connection and hands out its services: the interactive shell,
// commands typed into that shell (Run), hidden commands (Exec) and file
// access (FS), the latter two as the login user or, through Root, as root.
// Hidden channels share a budget, so the server's session limit is never hit
// by accident.
package conn

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"

	"github.com/pkg/sftp"

	"go-ssh/internal/config"
	"go-ssh/internal/sshclient"
	"go-ssh/internal/transfer"
)

// ErrClosed is returned for services asked for after Close.
var ErrClosed = errors.New("connection closed")

// Login is how the connection logged in, as far as services need it.
type Login struct {
	User string
	// Password is the login password, "" for key logins. Root tries it for
	// sudo.
	Password string
}

// Info describes the connection.
type Info struct {
	HostKey      config.HostKey
	AuthMethods  []string
	UsedPassword bool
}

// Conn is one authenticated connection and its services. It is safe for
// concurrent use.
type Conn struct {
	c      *sshclient.Client
	login  Login
	budget *budget
	root   *Root

	done     chan struct{}
	err      error
	timedOut atomic.Bool // the server stopped answering

	mu     sync.Mutex
	fs     transfer.RemoteFS // login user's file access, nil until FS
	sc     *sftp.Client      // behind fs when it is SFTP
	closed bool

	// The interactive shell and the commands typed into it, see Run.
	shell    *sshclient.Shell
	tap      *shellTap
	shellPID int      // the shell's process on the server, 0 if unknown
	starting bool     // Run is typing a command
	last     *command // started last, nil if none
}

// New takes over c. Close the Conn, not c, when done.
func New(c *sshclient.Client, l Login) *Conn {
	cn := &Conn{c: c, login: l, budget: newBudget(DefaultBudget), done: make(chan struct{})}
	cn.root = newRoot(cn)
	go func() {
		cn.err = c.Wait()
		if cn.timedOut.Load() {
			cn.err = ErrTimeout
		}
		close(cn.done)
	}()
	go cn.keepAlive(keepAliveEvery, keepAliveTimeout)
	return cn
}

// Info returns facts about the connection.
func (cn *Conn) Info() Info {
	return Info{HostKey: cn.c.HostKey, AuthMethods: cn.c.AuthMethods, UsedPassword: cn.c.UsedPassword}
}

// OffersPublicKey reports whether the server allows key login.
func (cn *Conn) OffersPublicKey() bool { return cn.c.OffersPublicKey() }

// Login returns how the connection logged in.
func (cn *Conn) Login() Login { return cn.login }

// Shell opens the interactive shell with a PTY of the given size. It does
// not count against the budget of hidden channels. A connection has one
// interactive shell; it is the one Run types commands into.
func (cn *Conn) Shell(cols, rows int, out io.Writer) (*sshclient.Shell, error) {
	tap := &shellTap{out: out}
	sh, err := cn.c.StartShell(cols, rows, tap)
	if err != nil {
		return nil, err
	}
	cn.mu.Lock()
	cn.shell, cn.tap = sh, tap
	cn.mu.Unlock()
	return sh, nil
}

// Exec runs cmd as the login user in a hidden session; see
// sshclient.Client.Exec. It waits for a free channel first.
func (cn *Conn) Exec(ctx context.Context, cmd string, stdin io.Reader, stdout io.Writer) error {
	_, err := withSlot(ctx, cn.budget, func() (struct{}, error) {
		return struct{}{}, cn.c.Exec(ctx, cmd, stdin, stdout)
	}, func(struct{}) bool { return false })
	return err
}

// startPipe starts cmd as a long-running hidden command. Its slot stays
// taken until the pipe ends.
func (cn *Conn) startPipe(ctx context.Context, cmd string) (*sshclient.Pipe, error) {
	p, err := withSlot(ctx, cn.budget, func() (*sshclient.Pipe, error) {
		return cn.c.StartPipe(cmd)
	}, func(*sshclient.Pipe) bool { return true })
	if err != nil {
		return nil, err
	}
	go func() {
		<-p.Done()
		cn.budget.release()
	}()
	return p, nil
}

// FS returns file access as the login user: SFTP when the server offers
// it, shell commands otherwise. The transport is picked on first use and
// kept; a lost SFTP session is opened again on the next call.
func (cn *Conn) FS(ctx context.Context) (transfer.RemoteFS, error) {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	if cn.fs != nil {
		return cn.fs, nil
	}
	if cn.closed {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sc, err := withSlot(ctx, cn.budget, cn.c.SFTP, func(*sftp.Client) bool { return true })
	switch {
	case err == nil:
		cn.sc, cn.fs = sc, transfer.SFTP{C: sc}
		go func() {
			sc.Wait()
			cn.budget.release()
			cn.mu.Lock()
			if cn.sc == sc {
				cn.sc, cn.fs = nil, nil
			}
			cn.mu.Unlock()
		}()
	case ctx.Err() != nil:
		return nil, ctx.Err()
	default:
		cn.fs = transfer.Shell{Ex: cn}
	}
	return cn.fs, nil
}

// Root returns the root service of the connection.
func (cn *Conn) Root() *Root { return cn.root }

// Done is closed when the connection has ended, closed or lost.
func (cn *Conn) Done() <-chan struct{} { return cn.done }

// Err returns why the connection ended once Done is closed.
func (cn *Conn) Err() error { return cn.err }

// Close ends the services and then the connection.
func (cn *Conn) Close() {
	cn.mu.Lock()
	if cn.closed {
		cn.mu.Unlock()
		return
	}
	cn.closed = true
	sc := cn.sc
	cn.sc, cn.fs = nil, nil
	cn.mu.Unlock()
	cn.root.close()
	if sc != nil {
		sc.Close()
	}
	cn.c.Close()
}
